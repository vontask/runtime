import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Permission} from "@/api/access";
import {api, settle, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {activationQuery, approvalsQuery, workspaceExtensionsKey} from "./activation-queries";
import {
    approvalDetail,
    approvalKindLabel,
    approvalStateLabel,
    approvalTitle,
    decisionLabel,
} from "./activation-text";

type Decision = Schema<"ExtensionApprovalDecisionValue">;

interface ApprovalProps {
    readonly approval: Schema<"ExtensionApproval">;
    readonly activation: Schema<"ExtensionActivation">;
    readonly canDecide: boolean;
    readonly busy: boolean;
    readonly onDecide: (approval: Schema<"ExtensionApproval">, decision: Decision) => void;
}

function ApprovalText({approval}: {readonly approval: Schema<"ExtensionApproval">}): ReactElement {
    return (
        <>
            <span className="text-tiny font-medium tracking-wide text-ink-mute uppercase">
                {approvalKindLabel(approval.kind)} · requested for v{approval.requestedVersion}
            </span>
            <p className="mt-0.5 font-medium">{approvalTitle(approval)}</p>
            <p className="mt-0.5 max-w-2xl text-note text-ink-soft">{approvalDetail(approval)}</p>
        </>
    );
}

function PendingApproval({approval, activation, canDecide, busy, onDecide}: ApprovalProps): ReactElement {
    const {can} = useWorkspace();
    const {scopeId} = activation;

    const holdsPermission: boolean = approval.kind !== "permission"
        || can(approval.value as Permission, {scopeId});

    const allowed: boolean = canDecide && holdsPermission;

    return (
        <li className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3 border-b border-rule py-4">
            <div className="min-w-0 flex-1 basis-72">
                <ApprovalText approval={approval} />
                {canDecide && !holdsPermission && (
                    <p className="mt-1.5 text-note text-warn">
                        You need the {approvalTitle(approval)} permission at this scope to approve this request.
                    </p>
                )}
            </div>
            {allowed && (
                <div className="flex shrink-0 gap-2 pt-0.5">
                    <Button tone="primary" disabled={busy} onClick={() => onDecide(approval, "approve")}>
                        Approve
                    </Button>
                    <Button disabled={busy} onClick={() => onDecide(approval, "reject")}>
                        Reject
                    </Button>
                </div>
            )}
        </li>
    );
}

function ApprovedGrant({approval, canDecide, busy, onDecide}: ApprovalProps): ReactElement {
    return (
        <li className="flex flex-wrap items-start justify-between gap-x-6 gap-y-2 border-b border-rule py-3.5">
            <div className="min-w-0 flex-1 basis-72">
                <ApprovalText approval={approval} />
                <p className="mt-1 text-note text-ink-mute">
                    Approved{approval.decidedBy === undefined ? "" : ` by ${approval.decidedBy.name}`}.
                </p>
            </div>
            {canDecide && (
                <Button
                    small
                    disabled={busy}
                    onClick={() => onDecide(approval, "withdraw")}
                >
                    Withdraw
                </Button>
            )}
        </li>
    );
}

function DecidedApproval({approval}: {readonly approval: Schema<"ExtensionApproval">}): ReactElement {
    return (
        <li className="border-b border-rule py-3 text-ink-mute">
            <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
                <span className="font-medium text-ink-soft">{approvalTitle(approval)}</span>
                <span className="text-note">
                    {approvalStateLabel(approval.state)}
                    {approval.decidedBy === undefined ? "" : ` by ${approval.decidedBy.name}`}
                </span>
            </div>
            <p className="mt-0.5 text-note">{approvalDetail(approval)}</p>
        </li>
    );
}

/** Lists every request of an activation and lets an authorised person decide each one. */
export function ApprovalPanel({activation}: {readonly activation: Schema<"ExtensionActivation">}): ReactElement {
    const {id, slug, can, principal} = useWorkspace();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();
    const approvals = useQuery(approvalsQuery(id, activation.id));
    const [pendingId, setPendingId] = useState<string | undefined>();
    const canManage: boolean = can("scope.manage", {scopeId: activation.scopeId});
    const isPerson: boolean = principal.kind === "user";
    const canDecide: boolean = canManage && isPerson;

    const decide = useMutation({
        mutationFn: async ({approval, decision}: {
            readonly approval: Schema<"ExtensionApproval">;
            readonly decision: Decision;
        }) => {
            const current = await client.fetchQuery({
                ...activationQuery(id, activation.id),
                staleTime: 0,
            });

            await settle(api.POST(
                "/workspaces/{workspaceId}/extensions/activations/{activationId}/approvals/{approvalId}",
                {
                    params: {
                        path: {workspaceId: id, activationId: activation.id, approvalId: approval.id},
                    },
                    body: {revision: current.revision, decision},
                },
            ));

            return {approval, decision};
        },
        onMutate: ({approval}) => {
            setPendingId(approval.id);
        },
        onSuccess: async ({approval, decision}) => {
            await client.invalidateQueries({queryKey: workspaceExtensionsKey(id)});
            announce(`${approvalTitle(approval)} ${decisionLabel(decision)}`);

            if (decision === "reject" && activation.state === "pending_approval") {
                await navigate({to: "/$workspace/extensions", params: {workspace: slug}});
            }
        },
        onSettled: () => {
            setPendingId(undefined);
        },
    });

    if (approvals.error !== null && approvals.data === undefined) {
        return <Failure error={approvals.error} subject="the plugin requests" retry={approvals.refetch} />;
    }

    if (approvals.data === undefined) {
        return <Pending rows={3} label="Loading requests" />;
    }

    const items: readonly Schema<"ExtensionApproval">[] = approvals.data.items;
    const pending: readonly Schema<"ExtensionApproval">[] = items.filter(item => item.state === "pending");
    const approved: readonly Schema<"ExtensionApproval">[] = items.filter(item => item.state === "approved");

    const decided: readonly Schema<"ExtensionApproval">[] = items.filter(item =>
        item.state === "rejected" || item.state === "withdrawn");

    const approvable: readonly Schema<"ExtensionApproval">[] = pending.filter(item =>
        item.kind !== "permission" || can(item.value as Permission, {scopeId: activation.scopeId}));

    const canApproveAll: boolean = canDecide && pending.length > 1 && approvable.length === pending.length;

    async function approveAll(): Promise<void> {
        for (const approval of approvable) {
            try {
                await decide.mutateAsync({approval, decision: "approve"});
            } catch {
                return;
            }
        }
    }

    function decideOne(approval: Schema<"ExtensionApproval">, decision: Decision): void {
        decide.mutate({approval, decision});
    }

    const pendingNote: string = activation.state === "update_pending"
        ? `Version ${activation.version} keeps running until these requests are approved. `
            + "Rejecting any request cancels the update."
        : "Nothing runs until every request is approved. Each one is recorded in the audit log, "
            + "and you can withdraw an approval later.";

    return (
        <div className="grid gap-4">
            {pending.length > 0 && (
                <div>
                    <p className="max-w-3xl text-ink-soft">{pendingNote}</p>
                    {canApproveAll && (
                        <div className="mt-3">
                            <Button tone="primary" busy={decide.isPending} onClick={() => void approveAll()}>
                                Approve all requests
                            </Button>
                        </div>
                    )}
                    <ul className="mt-4 border-t border-edge">
                        {pending.map(approval => (
                            <PendingApproval
                                key={approval.id}
                                approval={approval}
                                activation={activation}
                                canDecide={canDecide}
                                busy={pendingId === approval.id || decide.isPending}
                                onDecide={decideOne}
                            />
                        ))}
                    </ul>
                    <div className="mt-3 max-w-xl">
                        <Refusal error={decide.error} />
                    </div>
                </div>
            )}
            {pending.length === 0 && activation.state === "pending_approval" && (
                <Callout tone="warning">
                    This activation is waiting for approval, but the server returned no pending requests.
                </Callout>
            )}
            {!canDecide && pending.length > 0 && (
                <Callout>
                    Only a person who may manage this scope and holds each requested permission can decide these
                    requests.
                </Callout>
            )}
            {approved.length > 0 && (
                <div>
                    <h3 className="font-semibold">Approved requests</h3>
                    <ul className="mt-2 border-t border-edge">
                        {approved.map(approval => (
                            <ApprovedGrant
                                key={approval.id}
                                approval={approval}
                                activation={activation}
                                canDecide={canDecide && !decide.isPending}
                                busy={pendingId === approval.id}
                                onDecide={decideOne}
                            />
                        ))}
                    </ul>
                </div>
            )}
            {decided.length > 0 && (
                <div>
                    <h3 className="font-semibold">Earlier decisions</h3>
                    <ul className="mt-2 border-t border-edge">
                        {decided.map(approval => <DecidedApproval key={approval.id} approval={approval} />)}
                    </ul>
                </div>
            )}
        </div>
    );
}
