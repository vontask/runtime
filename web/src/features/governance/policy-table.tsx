import {useInfiniteQuery, useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {policyHistoryQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {useDirectory} from "./directory";
import {PolicyDialog} from "./policy-dialog";
import {PolicyPlace} from "./policy-place";
import {APPROVAL_KINDS, describeSettings, KIND_ORDER, POLICY_KINDS, type PersonNames} from "./policy-text";
import {needsApproval, ProposeDialog} from "./propose-dialog";

type Policy = Schema<"Policy">;

interface Intent {
    readonly kind: "edit" | "history" | "delete";
    readonly policy: Policy;
}

interface DemandProps {
    readonly settings: Schema<"PolicySettings">;
    readonly kind: Schema<"PolicyKind">;
    readonly names: PersonNames;
}

function PolicyDemand({settings, kind, names}: DemandProps): ReactElement {
    return (
        <>
            {describeSettings(settings, kind, names)}
            {settings.mandatory && (
                <span className="block text-note text-ink-mute">Mandatory for everything below</span>
            )}
        </>
    );
}

export function PolicyTable({policies}: {readonly policies: readonly Policy[]}): ReactElement {
    const {slug, can} = useWorkspace();
    const navigate = useNavigate();
    const {names} = useDirectory();
    const [intent, setDialogIntent] = useState<Intent>();

    const sorted: readonly Policy[] = [...policies]
        .sort((left, right) => KIND_ORDER.indexOf(left.kind) - KIND_ORDER.indexOf(right.kind));

    function close(): void {
        setDialogIntent(undefined);
    }

    function edit(policy: Policy): void {
        if (APPROVAL_KINDS.includes(policy.kind)) {
            setDialogIntent({kind: "edit", policy});

            return;
        }

        void navigate({
            to: "/$workspace/policies/$policyId",
            params: {workspace: slug, policyId: policy.id},
            search: previous => ({env: previous.env}),
        });
    }

    return (
        <>
            <Ledger label="Policies" columns={["For", "Covers", "Asks for", "Last changed", ""]}>
                {sorted.map(policy => {
                    const {id, kind, scopeId, environmentId, settings, version, author, updatedAt} = policy;
                    const manageable: boolean = can("policy.manage", {scopeId, environmentId});
                    const label: string = POLICY_KINDS[kind].label;

                    return (
                        <tr key={id}>
                            <Cell><span className="font-semibold">{label}</span></Cell>
                            <Cell label="Covers"><PolicyPlace policy={policy} /></Cell>
                            <Cell label="Asks for"><PolicyDemand settings={settings} kind={kind} names={names} /></Cell>
                            <Cell label="Last changed">
                                <Moment at={updatedAt} />{" "}
                                <span className="text-ink-mute">by {author.name}, v{version}</span>
                            </Cell>
                            <Cell>
                                <Menu
                                    trigger={(
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="more"
                                            aria-label={`Actions for the ${label.toLowerCase()} policy`}
                                        />
                                    )}
                                >
                                    {manageable && <Item onSelect={() => edit(policy)}>Edit</Item>}
                                    <Item onSelect={() => setDialogIntent({kind: "history", policy})}>
                                        Version history
                                    </Item>
                                    {manageable && (
                                        <Item
                                            icon="remove"
                                            danger
                                            onSelect={() => setDialogIntent({kind: "delete", policy})}
                                        >
                                            Delete
                                        </Item>
                                    )}
                                </Menu>
                            </Cell>
                        </tr>
                    );
                })}
            </Ledger>
            {intent?.kind === "edit" && <PolicyDialog policy={intent.policy} onClose={close} />}
            {intent?.kind === "history" && <HistoryDialog policy={intent.policy} names={names} onClose={close} />}
            {intent?.kind === "delete" && <RemovalDialog policy={intent.policy} onClose={close} />}
        </>
    );
}

interface DialogProps {
    readonly policy: Policy;
    readonly onClose: () => void;
}

interface HistoryProps extends DialogProps {
    readonly names: PersonNames;
}

function HistoryDialog({policy, names, onClose}: HistoryProps): ReactElement {
    const {id} = useWorkspace();
    const query = useInfiniteQuery(policyHistoryQuery(id, policy.id));
    const versions: readonly Schema<"PolicyVersion">[] = query.data?.pages.flatMap(page => page.items) ?? [];

    return (
        <Dialog
            open
            wide
            title={`${POLICY_KINDS[policy.kind].label} policy history`}
            summary={<PolicyPlace policy={policy} />}
            onClose={onClose}
        >
            <div className="overflow-y-auto px-5 pt-1 pb-5">
                {query.error !== null && <Failure error={query.error} subject="its history" retry={query.refetch} />}
                {query.isPending && <Pending rows={3} />}
                {versions.length > 0 && (
                    <Ledger label="Versions" columns={["Version", "Asks for", "Changed"]}>
                        {versions.map(({version, settings, deleted, author, createdAt}) => (
                            <tr key={version}>
                                <Cell>
                                    <span className="font-mono text-code">v{version}</span>
                                    {version === policy.version && (
                                        <span className="ml-2 text-note text-ink-mute">In use</span>
                                    )}
                                </Cell>
                                <Cell label="Asks for">
                                    {deleted
                                        ? "Deleted"
                                        : <PolicyDemand settings={settings} kind={policy.kind} names={names} />}
                                </Cell>
                                <Cell label="Changed">
                                    <Moment at={createdAt} /> <span className="text-ink-mute">by {author.name}</span>
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
                <More query={query} />
            </div>
        </Dialog>
    );
}

function RemovalDialog({policy, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/policies/{policyId}", {
            params: {path: {workspaceId: id, policyId: policy.id}},
        })),
        onSuccess: () => {
            announce("Policy deleted");

            onClose();
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "policy"]}),
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "policy.delete", resourceId: policy.id}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog
            open
            title={`Delete this ${POLICY_KINDS[policy.kind].label.toLowerCase()} policy?`}
            summary={<PolicyPlace policy={policy} />}
            onClose={onClose}
        >
            <Form
                action="Delete policy"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {policy.kind === "loop"
                        && "The next policy above takes over here. Without one, Loop does not watch these files."}
                    {policy.kind === "detection"
                        && "Its rules stop counting here. Built-in detection and other policies still apply."}
                    {policy.kind === "protected"
                        && "People with file access may be able to read this path. Other protected paths still apply."}
                    {APPROVAL_KINDS.includes(policy.kind)
                        && "The next policy above takes over here. Without one, nothing needs approval. Whatever waits "
                            + "because of this policy no longer has to meet it."}
                </p>
            </Form>
        </Dialog>
    );
}
