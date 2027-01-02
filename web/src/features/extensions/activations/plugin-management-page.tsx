import {useMutation, useQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Select} from "@/ui/field";
import {ContextMenu, Item, Menu} from "@/ui/menu";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {availablePluginsQuery, activationsQuery, useActivationRefresh} from "./activation-queries";
import {
    PLUGINS_EXPERIMENTAL_TEXT,
    dashboardSummary,
    requestSummary,
    stateDetail,
    stateLabel,
    stateTone,
} from "./activation-text";

function scopeLabel(workspaceName: string, scope: Schema<"Scope"> | undefined): string {
    if (scope === undefined) {
        return "Unknown place";
    }

    return scope.kind === "root" ? `${workspaceName} (whole workspace)` : `${scope.name} (${scope.kind})`;
}

function ActivationRow({activation}: {readonly activation: Schema<"ExtensionActivation">}): ReactElement {
    const {slug, name, findScope} = useWorkspace();
    const navigate = useNavigate();
    const scope = findScope(activation.scopeId)?.scope;
    const {manifest} = activation;

    const link = {
        to: "/$workspace/extensions/$activationId",
        params: {workspace: slug, activationId: activation.id},
    } as const;

    const items: ReactElement = (
        <>
            <Item onSelect={() => void navigate(link)}>Manage</Item>
            <Item icon="copy" onSelect={() => void navigator.clipboard.writeText(activation.packageId)}>
                Copy package ID
            </Item>
        </>
    );

    return (
        <ContextMenu items={items}>
            <li className="flex flex-wrap items-center justify-between gap-x-6 gap-y-1 border-b border-rule py-2">
                <div className="min-w-0 flex-1 basis-72">
                    <Link
                        {...link}
                        data-resource
                        className="font-medium decoration-edge underline-offset-3 hover:underline"
                    >
                        {manifest.name}
                    </Link>
                    <span className="ml-2 text-note text-ink-mute">
                        {`${activation.packageId} ${activation.version} · ${scopeLabel(name, scope)}`}
                    </span>
                    <p className={`text-note ${activation.state === "degraded" ? "text-warn" : "text-ink-mute"}`}>
                        {activation.state === "active" ? manifest.description : stateDetail(activation)}
                    </p>
                </div>
                <div className="flex shrink-0 items-center gap-3">
                    <Status tone={stateTone(activation.state)}>{stateLabel(activation.state)}</Status>
                    <Menu
                        trigger={<Button small tone="quiet" icon="more" aria-label={`Actions for ${manifest.name}`} />}
                    >
                        {items}
                    </Menu>
                </div>
            </li>
        </ContextMenu>
    );
}

function ActivationList(): ReactElement {
    const {id, holds} = useWorkspace();
    const activations = useQuery({...activationsQuery(id), enabled: holds("config.read")});
    const [search, setSearch] = useState("");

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
                A workspace manager can activate an installed plugin.
            </Empty>
        );
    }

    const needle: string = search.trim().toLowerCase();

    const shown = activations.data.filter(activation =>
        `${activation.manifest.name} ${activation.packageId}`.toLowerCase().includes(needle));

    return (
        <>
            {activations.data.length > 5 && (
                <Toolbar label="Activated plugins">
                    <SearchField label="Search activated plugins" value={search} onChange={setSearch} />
                </Toolbar>
            )}
            {shown.length === 0
                ? (
                    <Empty
                        title="No plugin matches"
                        action={<Button onClick={() => setSearch("")}>Clear search</Button>}
                    />
                )
                : (
                    <ul className="border-t border-rule">
                        {shown.map(activation => <ActivationRow key={activation.id} activation={activation} />)}
                    </ul>
                )}
        </>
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
                    label="Applies to"
                    hint="Includes everything inside the group or application you choose."
                    error={scopeId === "" ? "You cannot manage any group or application here." : undefined}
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
            <ul className="border-t border-rule">
                {available.data.items.map(plugin => (
                    <li
                        key={plugin.packageId}
                        className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-b border-rule py-2"
                    >
                        <div className="min-w-0 flex-1 basis-72">
                            <span className="font-medium">{plugin.name}</span>
                            <span className="ml-2 text-note text-ink-mute">{`${plugin.packageId} ${plugin.version}`}</span>
                            {!plugin.compatible && (
                                <span className="ml-3">
                                    <Status tone="warning">Incompatible with this server</Status>
                                </span>
                            )}
                            <p className="text-note text-ink-soft">{plugin.description}</p>
                            <p className="text-note text-ink-mute">
                                {`${plugin.manifest.publisher.name} · ${dashboardSummary(plugin.manifest)} · `}
                                {requestSummary(plugin.manifest)}
                            </p>
                        </div>
                        <Button disabled={!plugin.compatible} onClick={() => setChoosing(plugin)}>Activate</Button>
                    </li>
                ))}
            </ul>
            {choosing !== undefined && <ActivateDialog plugin={choosing} onClose={() => setChoosing(undefined)} />}
        </>
    );
}

/** Lists plugins activated in the workspace and the installed plugins a workspace manager may activate. */
export function PluginManagementPage(): ReactElement {
    const {holds, tree, can} = useWorkspace();
    const rootId: string | undefined = tree.root?.scope.id;
    const canActivate: boolean = rootId !== undefined && can("scope.manage", {scopeId: rootId});

    return (
        <Page title="Plugins" summary={PLUGINS_EXPERIMENTAL_TEXT}>
            {holds("config.read") && (
                <Section title="Activated plugins">
                    <ActivationList />
                </Section>
            )}
            {canActivate && (
                <Section title="Available plugins">
                    <AvailableList />
                </Section>
            )}
        </Page>
    );
}
