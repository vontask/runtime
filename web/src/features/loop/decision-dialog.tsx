import {useMutation, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {refreshResources} from "@/api/refresh";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Textarea} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {ACTIONS, describeEffect, listActions, type LoopAction} from "./loop-actions";
import {explainReason, STATES, type LiveChange} from "./loop-text";

type Verdict = Schema<"LoopVerdict">;

/** The most changes that the server accepts in one request. */
const CHANGE_LIMIT = 200;

export const REASON_LIMIT = 500;

/** What a decision can have changed besides the live changes themselves. */
const AFFECTED: ReadonlySet<string> = new Set(["loop", "proposal", "draft", "revision", "audit"]);

interface DialogProps {
    readonly changes: readonly LiveChange[];
    readonly action: LoopAction;
    readonly onDone?: () => void;
    readonly onClose: () => void;
}

/** Takes one decision for any number of changes and says what became of each. */
export function DecisionDialog({changes, action, onDone, onClose}: DialogProps): ReactElement {
    const {id, can} = useWorkspace();
    const [reason, setReasonText] = useState("");
    const client = useQueryClient();
    const announce = useToast();
    const {label} = ACTIONS[action];
    const {file, configuration} = describeEffect(action, changes);
    const [first] = changes;
    const unable: number = changes.filter(change => !listActions(change, can).includes(action)).length;
    const destructive: boolean = action === "restore";
    const subject: string = changes.length === 1 ? first?.path ?? "" : countNoun(changes.length, "change");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/loop/decisions", {
            params: {path: {workspaceId: id}},
            body: {changeIds: changes.map(change => change.id), action, reason: reason.trim()},
        })),
        onSuccess: ({items}) => {
            const [only] = items;

            // A single decision that led nowhere else needs no report of its own.
            if (items.length === 1 && only?.accepted === true && only.proposalId === undefined) {
                announce(only.revision === undefined ? `${label} accepted` : `Published as r${only.revision}`);

                onClose();
                onDone?.();
            }
        },
        onSettled: () => refreshResources(client, id, resource => AFFECTED.has(resource)),
    });

    if (mutation.data !== undefined) {
        return (
            <OutcomeDialog
                changes={changes}
                action={action}
                verdicts={mutation.data.items}
                onClose={() => {
                    onClose();
                    onDone?.();
                }}
            />
        );
    }

    return (
        <Dialog open title={`${label}?`} summary={<span className="break-all">{subject}</span>} onClose={onClose}>
            <Form
                action={label}
                tone={destructive ? "danger" : "primary"}
                busy={mutation.isPending}
                blocked={reason.trim() === "" || changes.length > CHANGE_LIMIT}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <dl className="grid gap-x-4 gap-y-2 border-y border-rule py-3 sm:grid-cols-[7.5rem_minmax(0,1fr)]">
                    <dt className="text-ink-mute">Running file</dt>
                    <dd>{file}</dd>
                    <dt className="text-ink-mute">Configuration</dt>
                    <dd>{configuration}</dd>
                </dl>
                {unable > 0 && (
                    <Callout>
                        {unable === 1 ? "One change does" : `${unable} changes do`} not allow this. The result lists
                        {unable === 1 ? " it" : " them"} as refused, and the others continue.
                    </Callout>
                )}
                {changes.length > CHANGE_LIMIT && (
                    <Callout tone="warning">Choose at most {CHANGE_LIMIT} changes at once.</Callout>
                )}
                <Field label="Reason" hint="Appears in the history of the change and in the activity log.">
                    {links => (
                        <Textarea
                            {...links}
                            autoFocus
                            rows={2}
                            maxLength={REASON_LIMIT}
                            value={reason}
                            onChange={event => setReasonText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface OutcomeProps {
    readonly changes: readonly LiveChange[];
    readonly action: LoopAction;
    readonly verdicts: readonly Verdict[];
    readonly onClose: () => void;
}

function OutcomeDialog({changes, action, verdicts, onClose}: OutcomeProps): ReactElement {
    const accepted: number = verdicts.filter(verdict => verdict.accepted).length;
    const refused: number = verdicts.length - accepted;
    const lookup = new Map(changes.map(change => [change.id, change]));

    const ordered: readonly Verdict[] = [...verdicts]
        .sort((left, right) => Number(left.accepted) - Number(right.accepted));

    return (
        <Dialog
            open
            wide={verdicts.length > 1}
            title={refused === 0
                ? `${countNoun(accepted, "change")} ${ACTIONS[action].done}`
                : `${countNoun(refused, "change")} refused`}
            summary={refused > 0 && accepted > 0 && `${countNoun(accepted, "change")} ${ACTIONS[action].done}.`}
            onClose={onClose}
        >
            <Form action="Done" busy={false} error={null} onSubmit={onClose}>
                <ul className="border-t border-rule">
                    {ordered.map(verdict => (
                        <VerdictRow
                            key={verdict.changeId}
                            verdict={verdict}
                            change={lookup.get(verdict.changeId)}
                            onLeave={onClose}
                        />
                    ))}
                </ul>
            </Form>
        </Dialog>
    );
}

interface RowProps {
    readonly verdict: Verdict;
    readonly change: LiveChange | undefined;
    readonly onLeave: () => void;
}

function VerdictRow({verdict, change, onLeave}: RowProps): ReactElement {
    const {slug} = useWorkspace();
    const {accepted, state, code, message, proposalId, revision} = verdict;

    return (
        <li className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-0.5 border-b border-rule py-2">
            <span className="min-w-0">
                <span className="font-mono text-code font-semibold break-all">{change?.path}</span>
                <span className="block text-note text-ink-mute">{change?.instanceName}</span>
            </span>
            {accepted
                ? (
                    <span className="flex items-center gap-3">
                        <Status tone={state === undefined ? "settled" : STATES[state].tone}>
                            {state === undefined ? "Accepted" : STATES[state].label}
                        </Status>
                        {proposalId !== undefined && (
                            <Link
                                to="/$workspace/proposals/$proposalId"
                                params={{workspace: slug, proposalId}}
                                onClick={onLeave}
                                className="underline decoration-edge underline-offset-3"
                            >
                                Open the proposal
                            </Link>
                        )}
                        {revision !== undefined && (
                            <Link
                                to="/$workspace/revisions/$number"
                                params={{workspace: slug, number: String(revision)}}
                                onClick={onLeave}
                                className="font-mono text-code underline decoration-edge underline-offset-3"
                            >
                                r{revision}
                            </Link>
                        )}
                    </span>
                )
                : (
                    <span className="max-w-md">
                        <Status tone="warning">Refused</Status>
                        <span className="block text-note text-ink-soft">{message ?? explainReason(code)}</span>
                    </span>
                )}
        </li>
    );
}
