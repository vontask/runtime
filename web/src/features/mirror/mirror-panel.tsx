import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, isCode, settle, unwrap, type Schema} from "@/api/client";
import {mirrorQuery, securityQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Renewal} from "@/features/identity/renewal";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {Divider, Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Callout, CodeNote, Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {PageActions, PageSummary, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {MirrorForm} from "./mirror-form";
import {explainDivergence, stateLabel, stateTone, stepLabel} from "./mirror-state";
import {OmissionList} from "./omission-list";
import {RecoveryList} from "./recovery-list";

type Mirror = Schema<"Mirror">;
type Intent = "create" | "edit" | "delete" | "accept" | "disable";

export function MirrorPanel(): ReactElement {
    const {id, can} = useWorkspace();
    const {data, error, refetch} = useQuery(mirrorQuery(id));
    const security = useQuery(securityQuery);
    const [intent, setIntent] = useState<Intent>();
    const manages: boolean = can("workspace.manage");
    const stale: boolean = security.data?.fresh === false;

    const recovers: boolean = manages && can("environment.manage") && can("scope.manage")
        && can("config.write") && can("secret.use");

    function close(): void {
        setIntent(undefined);
    }

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="the Git mirror" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending />;
    }

    return (
        <>
            {manages && stale && (
                <Renewal>You signed in a while ago. Sign in again to change the mirror or run a recovery.</Renewal>
            )}
            {data === null && (
                <Empty
                    title="No Git mirror"
                    action={manages && (
                        <Button tone="primary" icon="add" disabled={stale} onClick={() => setIntent("create")}>
                            Set up a mirror
                        </Button>
                    )}
                >
                    Copy the published configuration to a private Git repository, one commit for each revision, so that
                    the workspace can be rebuilt if the database and its backups are lost. A mirror holds no secret
                    values or assets and does not replace backups of the database.
                </Empty>
            )}
            {data !== null && <Overview
                mirror={data}
                manages={manages}
                stale={stale}
                confirming={intent === "disable"}
                onIntent={setIntent}
                onCancel={close}
            />}
            {data !== null && data.withheldEntries > 0 && <OmissionList />}
            {data !== null && recovers && <RecoveryList enabled={data.enabled} />}
            {intent === "create" && <MirrorForm mirror={undefined} onClose={close} />}
            {intent === "edit" && data !== null && <MirrorForm mirror={data} onClose={close} />}
            {intent === "delete" && data !== null && <DeleteDialog mirror={data} onClose={close} />}
            {intent === "accept" && data?.divergence !== undefined && (
                <AcceptDialog commit={data.divergence.commit} onClose={close} />
            )}
        </>
    );
}

interface OverviewProps {
    readonly mirror: Mirror;
    readonly manages: boolean;
    readonly stale: boolean;
    readonly confirming: boolean;
    readonly onIntent: (intent: Intent) => void;
    readonly onCancel: () => void;
}

function Overview(props: OverviewProps): ReactElement {
    const {mirror, manages, stale, confirming, onIntent, onCancel} = props;
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const {divergence} = mirror;

    async function reload(): Promise<void> {
        await client.invalidateQueries({queryKey: [id, "mirror"]});
    }

    const test = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/mirror/test", {
            params: {path: {workspaceId: id}},
        })),
    });

    const sync = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/mirror/sync", {
            params: {path: {workspaceId: id}},
        })),
        onSuccess: async () => {
            announce("Sync requested");

            await reload();
        },
    });

    const toggle = useMutation({
        mutationFn: (enabled: boolean) => unwrap(api.PATCH("/workspaces/{workspaceId}/mirror", {
            params: {path: {workspaceId: id}},
            body: {enabled},
        })),
        onSuccess: async (_mirror, enabled) => {
            announce(enabled ? "Mirror enabled" : "Mirror disabled");

            await reload();
        },
    });

    const actions: ReactNode = manages && (
        <>
            {mirror.enabled
                ? (
                    <Button tone="primary" icon="restart" busy={sync.isPending} onClick={() => sync.mutate()}>
                        Sync now
                    </Button>
                )
                : (
                    <Button tone="primary" disabled={stale} busy={toggle.isPending} onClick={() => toggle.mutate(true)}>
                        Enable
                    </Button>
                )}
            <Menu trigger={<Button icon="more" aria-label="Mirror actions" busy={test.isPending} />}>
                <Item onSelect={() => test.mutate()}>Test connection</Item>
                <Item disabled={stale} onSelect={() => onIntent("edit")}>Change</Item>
                {mirror.enabled && <Item disabled={stale} onSelect={() => onIntent("disable")}>Disable</Item>}
                <Divider />
                <Item danger icon="remove" disabled={stale} onSelect={() => onIntent("delete")}>Delete</Item>
            </Menu>
        </>
    );

    return (
        <Section title="Repository">
            <PageActions>{actions}</PageActions>
            <PageSummary>
                <Status tone={stateTone(mirror.state)}>{stateLabel(mirror.state)}</Status>
            </PageSummary>
            <p className="font-mono text-code break-all">{mirror.url}</p>
            <p className="mb-3 text-ink-mute">Branch {mirror.branch}</p>
            {confirming && (
                <Dialog open title="Disable the Git mirror?" onClose={onCancel}>
                    <Form
                        action="Disable mirror"
                        busy={toggle.isPending}
                        error={needsApproval(toggle.error) ? null : toggle.error}
                        onSubmit={() => toggle.mutate(false, {onSettled: onCancel})}
                        onCancel={onCancel}
                    >
                        <p>
                            Published revisions stop being copied until you enable it again. The repository keeps what
                            it already holds.
                        </p>
                    </Form>
                </Dialog>
            )}
            {needsApproval(toggle.error) && toggle.variables !== undefined ? (
                <ProposeDialog
                    subject={{
                        kind: "change",
                        change: {action: "mirror.update", resourceId: mirror.id, mirror: {enabled: toggle.variables}},
                    }}
                    refusal={toggle.error}
                    onClose={() => toggle.reset()}
                />
            ) : <Refusal error={toggle.error} />}
            <Refusal error={sync.error} />
            <Refusal error={test.error} />
            {test.data !== undefined && (
                <div className="mb-4 max-w-2xl" role="status">
                    <p className="font-medium">
                        {test.data.passed ? "The test passed." : "The test failed."}
                        {test.data.passed && test.data.empty === true && " The branch does not exist yet."}
                    </p>
                    <ul>
                        {test.data.steps.map(step => (
                            <li key={step.name} className="flex flex-wrap gap-x-3 border-b border-rule py-1">
                                <span className="w-32">{stepLabel(step.name)}</span>
                                <Status
                                    tone={step.outcome === "passed"
                                        ? "settled"
                                        : step.outcome === "failed" ? "failed" : "idle"}
                                >
                                    <span className="capitalize">{step.outcome}</span>
                                </Status>
                                {step.code !== undefined && (
                                    <span className="text-ink-soft">{step.message}</span>
                                )}
                            </li>
                        ))}
                    </ul>
                </div>
            )}
            {mirror.credential?.publicKey !== undefined && (
                <div className="mb-4 max-w-3xl">
                    <p className="mb-1 text-ink-soft">
                        {mirror.enabled
                            ? "The public half of the SSH key of this mirror."
                            : "Add this public key to the repository as a deploy key with write access, then test the "
                                + "connection and enable the mirror."}
                    </p>
                    <Snippet value={mirror.credential.publicKey} label="Copy public key" />
                </div>
            )}
            {mirror.state === "credential_required" && (
                <div className="mb-4 max-w-3xl">
                    <Callout tone="warning">
                        <p className="font-medium">The mirror needs a credential for its new address.</p>
                        <p>
                            Runtime discarded the earlier one when the mirror was redirected, so that it could not reach
                            another host. Copying continues as soon as you enter one, which needs no further approval.
                        </p>
                        {manages && (
                            <Button small className="mt-2" disabled={stale} onClick={() => onIntent("edit")}>
                                Enter the credential
                            </Button>
                        )}
                    </Callout>
                </div>
            )}
            {divergence !== undefined && (
                <div className="mb-4 max-w-3xl">
                    <Callout tone="warning">
                        <p className="font-medium">Copying has stopped until somebody decides how to continue.</p>
                        <p>{explainDivergence(divergence.code)}</p>
                        <p className="mt-1">
                            The branch ends with{" "}
                            <span className="font-mono text-code break-all">{divergence.commit}</span>
                            {divergence.revision !== undefined && `, which names revision ${divergence.revision}`}.
                        </p>
                        <p className="mt-1">
                            {divergence.acceptable
                                ? "Accepting keeps those commits in the history, and the next commit restores the "
                                    + "content of Runtime. Runtime never forces a push."
                                : "This branch cannot be continued. Choose another branch or repository."}
                        </p>
                        {manages && (
                            <div className="mt-2 flex flex-wrap gap-2">
                                {divergence.acceptable && (
                                    <Button small disabled={stale} onClick={() => onIntent("accept")}>
                                        Accept and continue
                                    </Button>
                                )}
                                <Button small disabled={stale} onClick={() => onIntent("edit")}>
                                    Choose another branch or repository
                                </Button>
                            </div>
                        )}
                    </Callout>
                </div>
            )}
            {mirror.code !== undefined && mirror.state !== "credential_required" && (
                <div className="mb-4 max-w-3xl">
                    <Callout tone="warning">
                        {mirror.message ?? "The last copy to the repository failed."}
                        <CodeNote code={mirror.code} />
                    </Callout>
                </div>
            )}
            <dl className="grid gap-4 border-y border-rule py-4 sm:grid-cols-2 lg:grid-cols-4">
                <Fact label="Revisions">{mirror.mirroredRevision} of {mirror.publishedRevision} mirrored</Fact>
                {mirror.pendingRevisions > 0 && (
                    <Fact label="Waiting">
                        {`${mirror.pendingRevisions} revision${mirror.pendingRevisions === 1 ? "" : "s"}`}
                    </Fact>
                )}
                {mirror.behindSince !== undefined && (
                    <Fact label="Behind since"><Moment at={mirror.behindSince} /></Fact>
                )}
                <Fact label="Last accepted">
                    {mirror.mirroredAt === undefined ? "Nothing yet" : <Moment at={mirror.mirroredAt} />}
                </Fact>
                {mirror.nextAttemptAt !== undefined && (
                    <Fact label="Next attempt"><Moment at={mirror.nextAttemptAt} /></Fact>
                )}
                <Fact label="Commit">
                    <span className="font-mono text-code">{mirror.commit?.slice(0, 12) ?? "None"}</span>
                </Fact>
                <Fact label="Excluded">
                    {mirror.withheldEntries === 0
                        ? "None"
                        : <a href="#withheld" className="underline">{mirror.withheldEntries} entries</a>}
                </Fact>
            </dl>
        </Section>
    );
}

function Fact({label, children}: {readonly label: string; readonly children: ReactNode}): ReactElement {
    return (
        <div>
            <dt className="text-note text-ink-mute">{label}</dt>
            <dd className="mt-0.5 break-words">{children}</dd>
        </div>
    );
}

function DeleteDialog({mirror, onClose}: {readonly mirror: Mirror; readonly onClose: () => void}): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/mirror", {params: {path: {workspaceId: id}}})),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "mirror"]});

            announce("Mirror deleted");

            onClose();
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "mirror.delete", resourceId: mirror.id}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title="Delete the Git mirror?" onClose={onClose}>
            <Form
                action="Delete mirror"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Runtime forgets the repository and its credential, and deletes the recoveries from it. The
                    repository keeps everything it holds, and anything a recovery created stays.
                </p>
            </Form>
        </Dialog>
    );
}

function AcceptDialog({commit, onClose}: {readonly commit: string; readonly onClose: () => void}): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/mirror/accept", {
            params: {path: {workspaceId: id}},
            body: {commit},
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "mirror"]});

            announce("Divergence accepted");

            onClose();
        },
        // The branch has moved, so the page has to show the commit that is there now.
        onError: async error => {
            if (isCode(error, "mirror_moved")) {
                await client.invalidateQueries({queryKey: [id, "mirror"]});
            }
        },
    });

    return (
        <Dialog open title="Accept the commits on the branch?" onClose={onClose}>
            <Form
                action="Accept and continue"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    The next commit is added on top of <span className="font-mono text-code break-all">{commit}</span> and
                    restores the configuration of Runtime. Nothing is overwritten.
                </p>
            </Form>
        </Dialog>
    );
}
