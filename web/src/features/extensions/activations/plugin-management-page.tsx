import {useMutation, useQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Select} from "@/ui/field";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {availablePluginsQuery, activationsQuery, useActivationRefresh} from "./activation-queries";
import {
    PLUGINS_EXPERIMENTAL_TEXT,
    dashboardSummary,
    hasBackend,
    requestSummary,
    stateDetail,
    stateLabel,
    stateTone,
} from "./activation-text";

function scopeLabel(workspaceName: string, scope: Schema<"Scope"> | undefined): string {
    if (scope === undefined) {
        return "Unknown scope";
    }

    return scope.kind === "root" ? `${workspaceName} (whole workspace)` : `${scope.name} (${scope.kind})`;
}

function ExperimentalTag(): ReactElement {
    return (
        <span className="rounded-xs bg-sunk px-1.5 py-0.5 text-tiny font-medium text-ink-mute inset-ring inset-ring-rule">
            Experimental
        </span>
    );
}

interface ActivationRowProps {
    readonly activation: Schema<"ExtensionActivation">;
}

function ActivationRow({activation}: ActivationRowProps): ReactElement {
    const {slug, name, findScope} = useWorkspace();
    const scope = findScope(activation.scopeId)?.scope;
    const {manifest} = activation;

    return (
        <li className="flex flex-wrap items-start justify-between gap-x-6 gap-y-2 border-b border-rule py-4">
            <div className="min-w-0 flex-1 basis-72">
                <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                    <Link
                        to="/$workspace/extensions/$activationId"
                        params={{workspace: slug, activationId: activation.id}}
                        className="font-semibold decoration-edge underline-offset-3 hover:underline"
                    >
                        {manifest.name}
                    </Link>
                    <span className="font-mono text-note text-ink-mute">{activation.packageId}</span>
                    <span className="text-note text-ink-mute">v{activation.version}</span>
                    <ExperimentalTag />
                </div>
                <p className="mt-0.5 text-note text-ink-soft">{manifest.description}</p>
                <p className="mt-1 text-note text-ink-mute">
                    {manifest.publisher.name} · {scopeLabel(name, scope)}
                </p>
                {activation.state !== "active" && (
                    <p className={`mt-1.5 text-note ${activation.state === "degraded" ? "text-warn" : "text-ink-soft"}`}>
                        {stateDetail(activation)}
                    </p>
                )}
            </div>
            <div className="flex shrink-0 items-center gap-3 pt-0.5">
                <Status tone={stateTone(activation.state)}>{stateLabel(activation.state)}</Status>
                <Link
                    to="/$workspace/extensions/$activationId"
                    params={{workspace: slug, activationId: activation.id}}
                    className="text-note font-medium text-here underline decoration-here/45 underline-offset-2 hover:decoration-here"
                >
                    Manage
                </Link>
            </div>
        </li>
    );
}

function ActivationList(): ReactElement {
    const {id, holds} = useWorkspace();
    const activations = useQuery({...activationsQuery(id), enabled: holds("config.read")});

    if (activations.error !== null && activations.data === undefined) {
        return (
            <Failure
                error={activations.error}
                subject="the plugins in this workspace"
                retry={activations.refetch}
            />
        );
    }

    if (activations.data === undefined) {
        return <Pending rows={3} label="Loading plugins" />;
    }

    if (activations.data.length === 0) {
        return (
            <Empty title="No plugins are activated in this workspace yet">
                A workspace manager can activate an installed plugin below. Until one is active, every page looks and
                behaves as it did before.
            </Empty>
        );
    }

    return (
        <ul className="border-t border-edge">
            {activations.data.map(activation => <ActivationRow key={activation.id} activation={activation} />)}
        </ul>
    );
}

interface ActivateDialogProps {
    readonly plugin: Schema<"ExtensionAvailablePlugin">;
    readonly onClose: () => void;
}

function ActivateDialog({plugin, onClose}: ActivateDialogProps): ReactElement {
    const {slug, id, name, tree, can} = useWorkspace();
    const navigate = useNavigate();
    const refresh = useActivationRefresh(id);
    const announce = useToast();

    const scopes: readonly Schema<"Scope">[] = [...tree.nodes.values()]
        .map(node => node.scope)
        .filter(scope => can("scope.manage", {scopeId: scope.id}));

    const root = tree.root?.scope;

    const [scopeId, setScopeId] = useState<string>(root !== undefined && can("scope.manage", {scopeId: root.id})
        ? root.id
        : scopes[0]?.id ?? "");

    const activate = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/extensions/activations", {
            params: {path: {workspaceId: id}},
            body: {
                packageId: plugin.packageId,
                ...(scopeId === "" ? {} : {scopeId}),
            },
        })),
        onSuccess: async activation => {
            await refresh();
            announce(`Requested activation of ${plugin.name}. Review its requests to finish.`);

            await navigate({
                to: "/$workspace/extensions/$activationId",
                params: {workspace: slug, activationId: activation.id},
            });
        },
    });

    return (
        <Dialog
            open
            title={`Activate ${plugin.name}`}
            summary="Choose where the plugin applies. Nothing runs until you approve every request."
            onClose={onClose}
        >
            <Form
                action="Request activation"
                busy={activate.isPending}
                blocked={scopeId === ""}
                error={activate.error}
                onSubmit={() => activate.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    {plugin.name} {plugin.version} asks for: {requestSummary(plugin.manifest)}.
                </p>
                <Field
                    label="Scope"
                    hint="The plugin applies at this scope and everything beneath it in the workspace."
                    error={scopeId === "" ? "You cannot manage any scope in this workspace." : undefined}
                >
                    {links => (
                        <Select
                            {...links}
                            value={scopeId}
                            disabled={scopes.length === 0}
                            onChange={event => setScopeId(event.target.value)}
                        >
                            {scopes.map(scope => (
                                <option key={scope.id} value={scope.id}>
                                    {scopeLabel(name, scope)}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function AvailableList(): ReactElement | null {
    const {id, slug, holds, tree, can, principal} = useWorkspace();
    const rootId: string | undefined = tree.root?.scope.id;
    const canActivate: boolean = rootId !== undefined && can("scope.manage", {scopeId: rootId});
    const available = useQuery({...availablePluginsQuery(id), enabled: canActivate && holds("config.read")});
    const [choosing, setChoosing] = useState<Schema<"ExtensionAvailablePlugin"> | undefined>();
    const administers: boolean = principal.user?.administrator === true;

    if (!canActivate) {
        return null;
    }

    if (available.error !== null && available.data === undefined) {
        return <Failure error={available.error} subject="the available plugins" retry={available.refetch} />;
    }

    if (available.data === undefined) {
        return <Pending rows={3} label="Loading available plugins" />;
    }

    if (available.data.items.length === 0) {
        return (
            <Empty
                title="No plugins are installed on this server"
                action={administers && (
                    <Link
                        to="/$workspace/settings/$section"
                        params={{workspace: slug, section: "extensions"}}
                        className="text-note font-medium text-here underline decoration-here/45 underline-offset-2 hover:decoration-here"
                    >
                        Open extension settings
                    </Link>
                )}
            >
                An installation administrator installs a plugin package before a workspace can activate it.
            </Empty>
        );
    }

    return (
        <>
            <ul className="border-t border-edge">
                {available.data.items.map(plugin => (
                    <li key={plugin.packageId} className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3 border-b border-rule py-4">
                        <div className="min-w-0 flex-1 basis-72">
                            <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                                <span className="font-semibold">{plugin.name}</span>
                                <span className="font-mono text-note text-ink-mute">{plugin.packageId}</span>
                                <span className="text-note text-ink-mute">v{plugin.version}</span>
                                <ExperimentalTag />
                                {!plugin.compatible && (
                                    <Status tone="warning">Incompatible with this server</Status>
                                )}
                            </div>
                            <p className="mt-0.5 max-w-2xl text-note text-ink-soft">{plugin.description}</p>
                            <p className="mt-1 text-note text-ink-mute">
                                {hasBackend(plugin.manifest) ? "WebAssembly backend" : "No backend"}
                                {" · "}
                                {dashboardSummary(plugin.manifest)}
                                {" · "}
                                {requestSummary(plugin.manifest)}
                            </p>
                        </div>
                        <Button
                            tone="primary"
                            disabled={!plugin.compatible}
                            onClick={() => setChoosing(plugin)}
                        >
                            Activate
                        </Button>
                    </li>
                ))}
            </ul>
            {choosing !== undefined && <ActivateDialog plugin={choosing} onClose={() => setChoosing(undefined)} />}
        </>
    );
}

/** Lists plugins activated in the workspace and the installed plugins a workspace manager may activate. */
export function PluginManagementPage(): ReactElement {
    const {name, holds, tree, can} = useWorkspace();
    const rootId: string | undefined = tree.root?.scope.id;
    const canActivate: boolean = rootId !== undefined && can("scope.manage", {scopeId: rootId});

    const summary: string = `Extend ${name} with dashboard parts and background work. `
        + "Each plugin acts with only the permissions you approve.";

    return (
        <Page title="Plugins" summary={summary}>
            <div className="mb-7 max-w-3xl">
                <Callout>
                    <p>
                        <strong className="font-semibold text-ink">Experimental.</strong>
                        {" "}
                        {PLUGINS_EXPERIMENTAL_TEXT.replace("Plugins are experimental. ", "")}
                    </p>
                </Callout>
            </div>
            {holds("config.read") && (
                <Section
                    title="Activated plugins"
                    note="Every plugin activated in this workspace, at the workspace root or a scope beneath it."
                >
                    <ActivationList />
                </Section>
            )}
            {canActivate && (
                <Section
                    title="Available plugins"
                    note={"Installed on this server and ready to activate. "
                        + "Activating adds the plugin at the scope you choose."}
                >
                    <AvailableList />
                </Section>
            )}
        </Page>
    );
}
