import {useMutation, useQuery} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Checkbox} from "@/ui/field";
import {Dialog, Form} from "@/ui/dialog";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {activationQuery, availablePluginsQuery, useActivationRefresh} from "./activation-queries";
import {
    PLUGINS_EXPERIMENTAL_TEXT,
    pointTypeLabel,
    stateDetail,
    stateLabel,
    stateTone,
} from "./activation-text";
import {ActivationLogs} from "./activation-logs";
import {ActivationSettingsPanel} from "./activation-settings";
import {ApprovalPanel} from "./approval-review";
import {clockTime} from "../extensions-text";

interface RemoveDialogProps {
    readonly activation: Schema<"ExtensionActivation">;
    readonly onClose: () => void;
}

function RemoveDialog({activation, onClose}: RemoveDialogProps): ReactElement {
    const {id, slug} = useWorkspace();
    const navigate = useNavigate();
    const refresh = useActivationRefresh(id);
    const announce = useToast();
    const [deleteStorage, setDeleteStorage] = useState(false);

    const remove = useMutation({
        mutationFn: () => settle(api.DELETE(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}",
            {
                params: {
                    path: {workspaceId: id, activationId: activation.id},
                    query: {revision: activation.revision, deleteStorage},
                },
            },
        )),
        onSuccess: async () => {
            await refresh();

            announce(deleteStorage
                ? `Removed ${activation.manifest.name} and deleted its stored data`
                : `Removed ${activation.manifest.name}. Its stored data is kept`);

            await navigate({to: "/$workspace/extensions", params: {workspace: slug}});
        },
    });

    return (
        <Dialog
            open
            title={`Remove ${activation.manifest.name}`}
            summary="Removal deletes this activation from the workspace. It cannot be undone."
            onClose={onClose}
        >
            <Form
                action={deleteStorage ? "Remove plugin and delete data" : "Remove plugin"}
                tone="danger"
                busy={remove.isPending}
                error={remove.error}
                onSubmit={() => remove.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    The plugin stops running and its dashboard parts are removed from every page. Its approved requests
                    and settings are discarded.
                </p>
                <Checkbox
                    label="Also delete the data this plugin stored in the workspace"
                    note="Leave this clear to keep the stored data for a future activation of the same plugin at this
                        scope. Deleting it cannot be undone."
                    checked={deleteStorage}
                    onChange={setDeleteStorage}
                />
            </Form>
        </Dialog>
    );
}

interface VersionSectionProps {
    readonly activation: Schema<"ExtensionActivation">;
    readonly canManage: boolean;
}

function VersionSection({activation, canManage}: VersionSectionProps): ReactElement {
    const {id, tree, can} = useWorkspace();
    const rootId: string | undefined = tree.root?.scope.id;
    const canList: boolean = canManage && rootId !== undefined && can("scope.manage", {scopeId: rootId});
    const available = useQuery({...availablePluginsQuery(id), enabled: canList});

    const latest: Schema<"ExtensionAvailablePlugin"> | undefined = available.data?.items
        .find(item => item.packageId === activation.packageId);

    const refresh = useActivationRefresh(id);
    const announce = useToast();
    const [confirming, setConfirming] = useState<"update" | "rollback">();

    const update = useMutation({
        mutationFn: (version: string) => unwrap(api.POST(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}/update",
            {
                params: {path: {workspaceId: id, activationId: activation.id}},
                body: {revision: activation.revision, version},
            },
        )),
        onSuccess: async updated => {
            setConfirming(undefined);
            await refresh();

            announce(updated.state === "update_pending"
                ? `Update to ${updated.pendingVersion ?? "the new version"} waits for approval`
                : `Updated ${updated.manifest.name} to ${updated.version}`);
        },
    });

    const rollback = useMutation({
        mutationFn: (version: string) => unwrap(api.POST(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}/rollback",
            {
                params: {path: {workspaceId: id, activationId: activation.id}},
                body: {revision: activation.revision, version},
            },
        )),
        onSuccess: async updated => {
            setConfirming(undefined);
            await refresh();
            announce(`Rolled back ${updated.manifest.name} to ${updated.version}`);
        },
    });

    const points: readonly Schema<"ExtensionExtensionPoint">[] = activation.manifest.dashboard?.extensionPoints ?? [];

    const canUpdate: boolean = canManage && latest !== undefined && latest.version !== activation.version
        && activation.state !== "pending_approval" && activation.state !== "update_pending"
        && latest.compatible;

    const canRollback: boolean = canManage && activation.previousVersion !== undefined
        && (activation.state === "active" || activation.state === "degraded" || activation.state === "disabled");

    const pendingNote: string = activation.pendingVersion === undefined
        ? ""
        : `, while ${activation.pendingVersion} waits for approval`;

    const previousNote: string = activation.previousVersion === undefined
        ? ""
        : `. Version ${activation.previousVersion} is kept for a rollback.`;

    const partsNote: string = points.length === 0
        ? "No dashboard parts."
        : `Dashboard parts: ${
            points.map(point => `${pointTypeLabel(point.type)} “${point.title}”`).join(", ")
        }.`;

    return (
        <div className="grid gap-3">
            <p className="max-w-3xl text-ink-soft">
                Version {activation.version} is running{pendingNote}{previousNote}
            </p>
            <p className="text-note text-ink-mute">
                {activation.manifest.backend === undefined || activation.manifest.backend === ""
                    ? "No WebAssembly backend."
                    : `WebAssembly backend: ${activation.manifest.backend}.`}
                {" "}
                {partsNote}
            </p>
            {(canUpdate || canRollback) && (
                <div className="flex flex-wrap gap-2 pt-1">
                    {canUpdate && latest !== undefined && (
                        <Button
                            tone="primary"
                            busy={update.isPending}
                            onClick={() => setConfirming("update")}
                        >
                            Update to {latest.version}
                        </Button>
                    )}
                    {canRollback && activation.previousVersion !== undefined && (
                        <Button
                            busy={rollback.isPending}
                            onClick={() => setConfirming("rollback")}
                        >
                            Roll back to {activation.previousVersion}
                        </Button>
                    )}
                </div>
            )}
            {confirming !== undefined && (
                <Dialog
                    open
                    title={confirming === "update"
                        ? `Update ${activation.manifest.name} to ${latest?.version ?? ""}?`
                        : `Roll back ${activation.manifest.name} to ${activation.previousVersion ?? ""}?`}
                    onClose={() => setConfirming(undefined)}
                >
                    <Form
                        action={confirming === "update" ? "Update plugin" : "Roll back"}
                        busy={update.isPending || rollback.isPending}
                        error={confirming === "update" ? update.error : rollback.error}
                        onSubmit={() => confirming === "update"
                            ? update.mutate(latest?.version ?? "")
                            : rollback.mutate(activation.previousVersion ?? "")}
                        onCancel={() => setConfirming(undefined)}
                    >
                        <p>
                            {confirming === "update"
                                ? "The running version is kept for a rollback. New requests wait for your approval."
                                : "The plugin runs the earlier version again."}
                        </p>
                    </Form>
                </Dialog>
            )}
        </div>
    );
}

function ActivationDetail({activation}: {readonly activation: Schema<"ExtensionActivation">}): ReactElement {
    const {id, slug, can, findScope} = useWorkspace();
    const refresh = useActivationRefresh(id);
    const announce = useToast();
    const [removing, setRemoving] = useState(false);
    const [stopping, setStopping] = useState(false);
    const scope = findScope(activation.scopeId)?.scope;
    const canManage: boolean = can("scope.manage", {scopeId: activation.scopeId});
    const {manifest} = activation;

    const reactivate = useMutation({
        mutationFn: (target: Schema<"ExtensionActivationTargetState">) => unwrap(api.PATCH(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}",
            {
                params: {path: {workspaceId: id, activationId: activation.id}},
                body: {revision: activation.revision, state: target},
            },
        )),
        onSuccess: async updated => {
            setStopping(false);
            await refresh();

            if (updated.state === "pending_approval") {
                announce(`${updated.manifest.name} waits for approval of its requests`);
            } else if (updated.state === "disabled") {
                announce(`${updated.manifest.name} deactivated`);
            } else {
                announce(`${updated.manifest.name} is active`);
            }
        },
    });

    const retry = useMutation({
        mutationFn: () => unwrap(api.POST(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}/retry",
            {
                params: {path: {workspaceId: id, activationId: activation.id}},
                body: {revision: activation.revision},
            },
        )),
        onSuccess: async () => {
            await refresh();
            announce(`Retried ${manifest.name}`);
        },
    });

    const tone = stateTone(activation.state);

    const scopeText: string = scope === undefined
        ? "an unknown scope"
        : scope.kind === "root"
            ? "the whole workspace"
            : `the ${scope.kind === "group" ? "group" : "application"} ${scope.name}`;

    const failureNote: string = activation.failureCount > 0
        ? `It has failed ${activation.failureCount} ${activation.failureCount === 1 ? "time" : "times"}. `
        : "";

    const circuitNote: string = activation.circuitUntil === undefined
        ? "Calls stay refused until someone retries."
        : `Calls stay refused until ${clockTime(activation.circuitUntil)}, unless someone retries sooner.`;

    return (
        <Page
            title={manifest.name}
            crumbs={[
                <Link key="plugins" to="/$workspace/extensions" params={{workspace: slug}} className="hover:underline">
                    Plugins
                </Link>,
            ]}
            summary={(
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
                    <Status tone={tone}>{stateLabel(activation.state)}</Status>
                    <span className="text-note">
                        {`${activation.packageId} ${activation.version}, for ${scopeText}`}
                    </span>
                </div>
            )}
            actions={canManage && (
                <>
                    {activation.state === "degraded" && (
                        <Button tone="primary" icon="restart" busy={retry.isPending} onClick={() => retry.mutate()}>
                            Retry
                        </Button>
                    )}
                    {activation.state === "disabled" && (
                        <Button
                            tone="primary"
                            busy={reactivate.isPending}
                            onClick={() => reactivate.mutate("active")}
                        >
                            Activate again
                        </Button>
                    )}
                    {(activation.state === "active" || activation.state === "degraded"
                        || activation.state === "update_pending") && (
                        <Button busy={reactivate.isPending} onClick={() => setStopping(true)}>
                            Deactivate
                        </Button>
                    )}
                    <Button tone="danger" icon="remove" onClick={() => setRemoving(true)}>Remove</Button>
                </>
            )}
        >
            <div className="grid gap-2">
                <p className="max-w-3xl text-ink-soft">{manifest.description}</p>
                <p className="max-w-3xl text-note text-ink-mute">{PLUGINS_EXPERIMENTAL_TEXT}</p>
                {activation.state !== "degraded" && (
                    <p className="max-w-3xl text-ink-soft">{stateDetail(activation)}</p>
                )}
                {activation.state === "degraded" && (
                    <div className="mt-2 max-w-3xl">
                        <Callout tone="warning">
                            <p>
                                {activation.degradedReason ?? "The plugin is degraded."}
                                {" "}
                                {failureNote}
                                {circuitNote}
                                {" "}
                                Dashboard parts of a degraded plugin are not loaded.
                            </p>
                        </Callout>
                    </div>
                )}
                <Refusal error={reactivate.error ?? retry.error} />
            </div>
            <Section title="Permissions and requests" note="The server enforces what you approve on every call.">
                <ApprovalPanel activation={activation} />
            </Section>
            <Section title="Version and dashboard parts">
                <VersionSection activation={activation} canManage={canManage} />
            </Section>
            <Section title="Settings" note="Secret settings are never shown again.">
                <ActivationSettingsPanel activation={activation} />
            </Section>
            <Section title="Recent logs" note="Newest first.">
                <ActivationLogs activationId={activation.id} />
            </Section>
            {stopping && (
                <Dialog open title={`Deactivate ${manifest.name}?`} onClose={() => setStopping(false)}>
                    <Form
                        action="Deactivate plugin"
                        busy={reactivate.isPending}
                        error={reactivate.error}
                        onSubmit={() => reactivate.mutate("disabled")}
                        onCancel={() => setStopping(false)}
                    >
                        <p>
                            Its pages and background work stop. Settings and stored data are kept, and you can activate
                            it again.
                        </p>
                    </Form>
                </Dialog>
            )}
            {removing && <RemoveDialog activation={activation} onClose={() => setRemoving(false)} />}
        </Page>
    );
}

/** Management page for one activation of a plugin in the workspace. */
export function ActivationDetailPage(): ReactElement {
    const {id} = useWorkspace();
    const {activationId = ""} = useParams({strict: false});
    const activation = useQuery(activationQuery(id, activationId));

    if (activation.error !== null && activation.data === undefined) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure error={activation.error} subject="this plugin activation" retry={activation.refetch} />
            </div>
        );
    }

    if (activation.data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    return <ActivationDetail key={activation.data.id} activation={activation.data} />;
}
