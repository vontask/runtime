import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, isCode, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Choice, Field, Input, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {Status} from "@/ui/status";

import {Notices} from "./update-parts";
import {SELECTIONS, STAGES} from "./update-state";

type Plan = Schema<"UpdatePlan">;
type Selection = Schema<"UpdateSelection">;
type Snapshot = Schema<"UpdateSnapshot">;

interface StartProps {
    readonly selection: Selection;
    /** The version to move to. Without one, the server chooses the available release. */
    readonly version: string | undefined;
    readonly onClose: () => void;
}

interface Choices {
    readonly selection: Selection;
    readonly snapshot: Snapshot;
}

function describeSize(bytes: number): string {
    return bytes >= 1e9 ? `${(bytes / 1e9).toFixed(1)} GB` : `${Math.max(1, Math.round(bytes / 1e6))} MB`;
}

/** Previews first, and starts exactly what was previewed by sending its digest with the same choices. */
export function StartDialog({selection, version, onClose}: StartProps): ReactElement {
    const {slug} = useWorkspace();
    const client = useQueryClient();
    const navigate = useNavigate();
    const [choices, setChoices] = useState<Choices>({selection, snapshot: "automatic"});
    const [timing, setTiming] = useState<"now" | "window">("now");
    const [reason, setReason] = useState("");
    const [accepted, setAccepted] = useState(false);
    const [plan, setPlan] = useState<Plan | undefined>(undefined);
    const [changed, setChanged] = useState(false);

    const preview = useMutation({
        mutationFn: (chosen: Choices) => unwrap(api.POST("/updates/preview", {
            body: {...chosen, ...(version === undefined ? {} : {version})},
        })),
        onSuccess: setPlan,
    });

    const start = useMutation({
        mutationFn: (previewed: Plan) => unwrap(api.POST("/updates/runs", {
            params: {header: {"Idempotency-Key": createKey()}},
            body: {
                ...choices,
                version: previewed.toVersion,
                digest: previewed.digest,
                timing,
                ...(reason.trim() === "" ? {} : {reason: reason.trim()}),
            },
        })),
        onSuccess: run => {
            void client.invalidateQueries({queryKey: ["updates"]});
            void navigate({to: "/$workspace/updates/$runId", params: {workspace: slug, runId: run.id}});
        },
        onError: error => {
            // The outcome is no longer what was shown, so show the new one before anything can start.
            if (isCode(error, "update_plan_changed", "update_blocked")) {
                setChanged(isCode(error, "update_plan_changed"));
                setPlan(undefined);
                setAccepted(false);
                preview.mutate(choices);
            }
        },
    });

    const external: boolean = choices.snapshot === "external";
    const blocked: boolean = plan !== undefined && (plan.blockers.length > 0 || (external && !accepted));

    function choose(update: Partial<Choices>): void {
        setChoices(previous => ({...previous, ...update}));
        setPlan(undefined);
        setAccepted(false);
        setChanged(false);
        preview.reset();
        start.reset();
    }

    return (
        <Dialog open wide title="Update Runtime" onClose={onClose}>
            <Form
                action={plan === undefined ? "Preview" : "Start update"}
                busy={preview.isPending || start.isPending}
                blocked={blocked}
                error={preview.error ?? (isCode(start.error, "update_plan_changed") ? null : start.error)}
                onSubmit={() => {
                    if (plan === undefined) {
                        preview.mutate(choices);
                    } else {
                        start.mutate(plan);
                    }
                }}
                onCancel={onClose}
            >
                <Field label="What to update">
                    {links => (
                        <Select
                            {...links}
                            value={choices.selection}
                            onChange={event => choose({selection: event.target.value as Selection})}
                        >
                            {Object.entries(SELECTIONS).map(([value, text]) => (
                                <option key={value} value={value}>{text}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Database backup">
                    {links => (
                        <Select
                            {...links}
                            value={choices.snapshot}
                            onChange={event => choose({snapshot: event.target.value as Snapshot})}
                        >
                            <option value="automatic">Runtime copies the database before migrating it</option>
                            <option value="external">I have a backup of my own (external)</option>
                        </Select>
                    )}
                </Field>
                {external && (
                    <Callout tone="warning">
                        <p className="mb-2">
                            With an external backup, Runtime restores nothing after a migration has begun. If the update
                            then fails, the server stays stopped until somebody restores your backup.
                        </p>
                        <Checkbox
                            label="I have a current backup of the database and will restore it myself"
                            checked={accepted}
                            onChange={setAccepted}
                        />
                    </Callout>
                )}
                {/* On its own, a scrolling fieldset collapses in the dialog's grid. */}
                <div>
                    <Choice
                        label="When to start"
                        value={timing}
                        options={[
                            {value: "now", label: "Now"},
                            {value: "window", label: "In the next window"},
                        ]}
                        onChange={setTiming}
                    />
                </div>
                <Field label="Reason" hint="Optional. Recorded in the installation's audit log.">
                    {links => (
                        <Input
                            {...links}
                            maxLength={2000}
                            value={reason}
                            onChange={event => setReason(event.target.value)}
                        />
                    )}
                </Field>
                {changed && (
                    <Callout tone="warning">
                        The outcome changed since you previewed it. Check the new preview before you start.
                    </Callout>
                )}
                {plan !== undefined && <PlanView plan={plan} />}
            </Form>
        </Dialog>
    );
}

function PlanView({plan}: {readonly plan: Plan}): ReactElement {
    const {blockers, warnings, assurances} = plan;

    return (
        <section aria-label="What would happen" className="grid gap-3 border-t border-edge pt-3">
            <p>
                <span className="font-semibold">{plan.fromVersion} to {plan.toVersion}.</span>
                {plan.serverChanges
                    ? " The Runtime server is replaced and stops answering for a short time."
                    : " The Runtime server is not replaced."}
                {` Machines to update: ${plan.agents}, in batches: ${plan.batches}, left out: ${plan.skippedAgents}.`}
                {` Database migrations to run: ${plan.pendingMigrations}.`}
                {plan.databaseBytes !== undefined && ` The copy needs ${describeSize(plan.databaseBytes)}.`}
                {" "}Managed applications keep running.
            </p>
            {blockers.length > 0 && (
                <div className="grid gap-2">
                    <h3 className="font-semibold">Blockers</h3>
                    <p className="text-ink-soft">Resolve these first. They cannot be overridden.</p>
                    <Notices items={blockers} />
                </div>
            )}
            {warnings.length > 0 && (
                <div className="grid gap-2">
                    <h3 className="font-semibold">Warnings</h3>
                    <Notices items={warnings} />
                </div>
            )}
            <div className="grid gap-1">
                <h3 className="font-semibold">If something fails</h3>
                <ul>
                    {assurances.map(({stage, automatic, message}) => (
                        <li key={stage} className="border-b border-rule py-1.5">
                            <Status tone={automatic ? "settled" : "warning"}>
                                {STAGES[stage]}: {automatic ? "recovers by itself" : "needs a person"}
                            </Status>
                            <p className="text-ink-soft">{message}</p>
                        </li>
                    ))}
                </ul>
            </div>
        </section>
    );
}
