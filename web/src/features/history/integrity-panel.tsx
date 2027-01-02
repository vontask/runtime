import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {checkpointQuery, retentionQuery, type Chain} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Button} from "@/ui/button";
import {Digest} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {Choice, Field, Input} from "@/ui/field";
import {formatExact, Moment} from "@/ui/moment";
import {Callout, CodeNote, Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {SettingRow, SettingsSection} from "@/ui/settings-layout";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

interface PanelProps {
    readonly chain: Chain;
}

/** Whether the log can still be trusted, and how much of it is kept. */
export function IntegrityPanel({chain}: PanelProps): ReactElement {
    return (
        <>
            <VerificationSection chain={chain} />
            <RetentionSection chain={chain} />
        </>
    );
}

function count(quantity: number, noun: string): string {
    return `${quantity.toLocaleString("en-AU")} ${noun}${quantity === 1 ? "" : "s"}`;
}

interface Saved {
    readonly sequence: number;
    readonly hash: string;
}

function VerificationSection({chain}: PanelProps): ReactElement {
    const checkpoint = useQuery(checkpointQuery(chain));
    const [comparing, setComparisonOpen] = useState(false);
    const [sequence, setSavedSequence] = useState("");
    const [hash, setSavedHash] = useState("");
    const filled: boolean = /^\d{1,15}$/.test(sequence.trim()) && /^[0-9a-f]{64}$/i.test(hash.trim());

    const verification = useMutation({
        mutationFn: (saved: Saved | undefined) => {
            const query = saved ?? {};

            return chain === undefined
                ? unwrap(api.GET("/audit/verification", {params: {query}}))
                : unwrap(api.GET("/workspaces/{workspaceId}/audit/verification", {
                    params: {path: {workspaceId: chain}, query},
                }));
        },
    });

    return (
        <Section
            title="Verification"
            note="Records are chained to each other and signed, so an altered or missing one can be found."
            actions={(
                <Button tone="primary" busy={verification.isPending} onClick={() => verification.mutate(undefined)}>
                    Verify now
                </Button>
            )}
        >
            <div role="status">
                {verification.isPending && <p className="py-2 text-ink-soft">Recalculating every record</p>}
                {verification.data !== undefined && !verification.isPending && (
                    <VerificationResult result={verification.data} />
                )}
            </div>
            <Refusal error={verification.error} />
            <dl className="mt-1 border-t border-edge">
                <div className="grid items-center gap-x-6 border-b border-rule py-2.5 sm:grid-cols-[14rem_minmax(0,1fr)]">
                    <dt className="text-ink-mute">Newest checkpoint</dt>
                    <dd>
                        {checkpoint.isPending && "Loading"}
                        {isCode(checkpoint.error, "not_found") && "No checkpoint has been sealed yet."}
                        {checkpoint.error !== null && !isCode(checkpoint.error, "not_found") && (
                            <span className="text-warn">{checkpoint.error.message}</span>
                        )}
                        {checkpoint.data !== undefined && (
                            <span className="flex flex-wrap items-center gap-x-3">
                                <span>Record {checkpoint.data.sequence.toLocaleString("en-AU")}</span>
                                <Digest value={checkpoint.data.hash} />
                                <span className="text-ink-mute">signed <Moment at={checkpoint.data.at} /></span>
                            </span>
                        )}
                    </dd>
                </div>
            </dl>
            <p className="mt-2 max-w-2xl text-ink-soft">
                Keep a checkpoint outside Runtime. Comparing with it later shows whether the whole log was rolled back,
                which the log alone cannot show.
            </p>
            {!comparing && (
                <Button small className="mt-3" onClick={() => setComparisonOpen(true)}>Compare with a saved checkpoint</Button>
            )}
            {comparing && (
                <form
                    className="mt-3 flex max-w-3xl flex-wrap items-end gap-3"
                    onSubmit={event => {
                        event.preventDefault();

                        verification.mutate({sequence: Number(sequence.trim()), hash: hash.trim().toLowerCase()});
                    }}
                >
                    <div className="w-32">
                        <Field label="Record number">
                            {links => (
                                <Input
                                    {...links}
                                    code
                                    inputMode="numeric"
                                    value={sequence}
                                    onChange={event => setSavedSequence(event.target.value)}
                                />
                            )}
                        </Field>
                    </div>
                    <div className="min-w-64 flex-1">
                        <Field label="Hash">
                            {links => (
                                <Input
                                    {...links}
                                    code
                                    value={hash}
                                    onChange={event => setSavedHash(event.target.value)}
                                />
                            )}
                        </Field>
                    </div>
                    <Button type="submit" disabled={!filled || verification.isPending}>Compare</Button>
                </form>
            )}
        </Section>
    );
}

function VerificationResult({result}: {readonly result: Schema<"AuditVerification">}): ReactElement {
    const {valid, intact, checked, pending, unproven, problem, pruned, breaks = []} = result;
    const verdict: string = intact ? "Intact" : "Valid, with accepted breaks";

    return (
        <div className="grid gap-2 border-t border-rule py-3">
            <span className="text-lead font-semibold">
                <Status tone={valid ? "settled" : "failed"}>{valid ? verdict : "Altered"}</Status>
            </span>
            {problem !== undefined && (
                <Callout tone="warning">
                    <p className="font-semibold">
                        {problem.sequence > 0
                            ? `The first problem is at record ${problem.sequence.toLocaleString("en-AU")}`
                            : "The log failed its check"}
                    </p>
                    <p>{problem.message}</p>
                    <p className="mt-1">
                        Keep the database as it is, and compare it with an export or a backup. Runtime does not repair a
                        broken log.
                    </p>
                    <CodeNote code={problem.code} />
                </Callout>
            )}
            <p className="text-ink-soft">
                {count(checked, "record")} checked.
                {pending > 0 && ` ${count(pending, "newer record")} not sealed yet, so not covered.`}
                {pruned !== undefined
                    && ` Records up to ${pruned.sequence.toLocaleString("en-AU")} were removed by the retention limit.`}
                {unproven > 0 && ` Earlier breaks left ${count(unproven, "record")} without proof.`}
            </p>
            {breaks.map(({segment, code, sequence, actor, at, reason}) => (
                <p key={segment} className="text-ink-soft">
                    {actor} accepted a break at record {sequence.toLocaleString("en-AU")} on {formatExact(at)}
                    {reason === undefined ? "." : `: ${reason}`} <code className="font-mono text-note">{code}</code>
                </p>
            ))}
        </div>
    );
}

interface RetentionProps extends PanelProps {
    readonly title?: string;
}

export function RetentionSection({chain, title = "Retention"}: RetentionProps): ReactElement {
    const {can} = useWorkspace();
    const {data, error, refetch} = useQuery(retentionQuery(chain));
    const [editing, setEditorOpen] = useState(false);
    const editable: boolean = chain === undefined || can("policy.manage");

    return (
        <SettingsSection
            title={title}
            actions={editable && data !== undefined && (
                <Button onClick={() => setEditorOpen(true)}>Change retention</Button>
            )}
        >
            {error !== null && <Failure error={error} subject="the retention limit" retry={refetch} />}
            {data === undefined && error === null && <Pending rows={1} />}
            {data !== undefined && (
                <SettingRow
                    label="Records are kept"
                    note={(
                        <>
                            {data.changedAt !== undefined && `Changed ${formatExact(data.changedAt)}. `}
                            {data.pruned !== undefined && `Records up to ${
                                data.pruned.sequence.toLocaleString("en-AU")
                            } have been removed. The rest still verifies from there.`}
                        </>
                    )}
                >
                    <span>{data.days === undefined ? "For good" : `For ${count(data.days, "day")}`}</span>
                </SettingRow>
            )}
            {editing && data !== undefined && (
                <RetentionDialog chain={chain} days={data.days} onClose={() => setEditorOpen(false)} />
            )}
        </SettingsSection>
    );
}

interface DialogProps extends PanelProps {
    readonly days: number | undefined;
    readonly onClose: () => void;
}

const SHORTEST = 30;
const LONGEST = 36_500;

function RetentionDialog({chain, days, onClose}: DialogProps): ReactElement {
    const [limited, setLimitEnabled] = useState(days !== undefined);
    const [length, setDayCount] = useState(String(days ?? 365));
    const client = useQueryClient();
    const announce = useToast();
    const chosen: number = /^\d+$/.test(length.trim()) ? Number(length.trim()) : Number.NaN;
    const valid: boolean = !limited || (chosen >= SHORTEST && chosen <= LONGEST);
    const retention: Schema<"AuditRetentionPut"> = limited ? {days: chosen} : {};

    const mutation = useMutation({
        mutationFn: () => chain === undefined
            ? unwrap(api.PUT("/audit/retention", {body: retention}))
            : unwrap(api.PUT("/workspaces/{workspaceId}/audit/retention", {
                params: {path: {workspaceId: chain}},
                body: retention,
            })),
        onSuccess: () => {
            announce("Retention changed");

            onClose();
        },
        onSettled: () => client.invalidateQueries({queryKey: retentionQuery(chain).queryKey}),
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "retention.update", retention}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title="Change retention" onClose={onClose}>
            <Form
                action="Change retention"
                tone={limited && (days === undefined || chosen < days) ? "danger" : "primary"}
                busy={mutation.isPending}
                blocked={!valid || (limited ? chosen === days : days === undefined)}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Choice
                    label="How long records are kept"
                    value={limited ? "limited" : "all"}
                    options={[
                        {value: "all", label: "Keep everything"},
                        {value: "limited", label: "Remove old records"},
                    ]}
                    onChange={value => setLimitEnabled(value === "limited")}
                />
                {limited && (
                    <Field
                        label="Days to keep"
                        error={valid ? undefined : `Enter a whole number from ${SHORTEST} to 36,500.`}
                    >
                        {links => (
                            <Input
                                {...links}
                                inputMode="numeric"
                                className="max-w-28"
                                value={length}
                                onChange={event => setDayCount(event.target.value)}
                            />
                        )}
                    </Field>
                )}
                {limited && valid && (days === undefined || chosen < days) && (
                    <Callout tone="warning">
                        Records older than {count(chosen, "day")} are removed and cannot be restored. Export them
                        first if you may need them.
                    </Callout>
                )}
            </Form>
        </Dialog>
    );
}
