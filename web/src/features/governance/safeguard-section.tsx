import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Select} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {Section} from "@/ui/page";

import type {FormProps} from "./loop-form";
import {AmountField, SettingRow} from "./setting-row";

type Response = Schema<"LoopResponse">;

const RESPONSES: Readonly<Record<Response, string>> = {
    continue: "Nothing",
    escalate: "Raise an alert",
    quarantine: "Quarantine the instance",
    shutdown: "Stop the instance",
};

const CONSEQUENCES: Readonly<Partial<Record<Response, string>>> = {
    quarantine: "The machine cuts the instance off from the network by itself, even without a connection to Runtime.",
    shutdown: "The machine stops the instance by itself, even without a connection to Runtime.",
};

/** Limits that suit most applications as they are, so they come last. */
export function SafeguardSection({draft, problems, place, onChange}: FormProps): ReactElement {
    const {mode, response} = draft;
    const consequence: string | undefined = CONSEQUENCES[response];

    return (
        <Section title="Safeguards" note="These defaults suit most applications.">
            {mode !== "disabled" && (
                <>
                    <SettingRow title="Unfinished edits" note="A file has to stay the same before its content is used.">
                        <AmountField
                            label="Wait for"
                            unit="seconds"
                            value={draft.settleSeconds}
                            problem={problems["settleSeconds"]}
                            onChange={value => onChange({settleSeconds: value})}
                        />
                    </SettingRow>
                    <SettingRow
                        title="Files that never settle"
                        note="At this rate, only the latest content is published, at longer intervals."
                    >
                        <div className="flex flex-wrap gap-x-6 gap-y-3">
                            <AmountField
                                label="After"
                                unit="published changes"
                                value={draft.churnChanges}
                                problem={problems["churnChanges"]}
                                onChange={value => onChange({churnChanges: value})}
                            />
                            <AmountField
                                label="Within"
                                unit="minutes"
                                value={draft.churnWindow}
                                problem={problems["churnWindow"]}
                                onChange={value => onChange({churnWindow: value})}
                            />
                            <AmountField
                                label="Then once every"
                                unit="minutes"
                                value={draft.churnQuiet}
                                problem={problems["churnQuiet"]}
                                onChange={value => onChange({churnQuiet: value})}
                            />
                        </div>
                    </SettingRow>
                    <SettingRow
                        title="Sudden loss of files"
                        note="Live changes pause for the application once an instance has reached both limits."
                    >
                        <div className="flex flex-wrap gap-x-6 gap-y-3">
                            <AmountField
                                label="Missing"
                                unit="files"
                                value={draft.lossFiles}
                                problem={problems["lossFiles"]}
                                onChange={value => onChange({lossFiles: value})}
                            />
                            <AmountField
                                label="Share of managed files"
                                unit="percent"
                                value={draft.lossPercent}
                                problem={problems["lossPercent"]}
                                onChange={value => onChange({lossPercent: value})}
                            />
                        </div>
                    </SettingRow>
                </>
            )}
            <SettingRow
                title="Machines without a connection"
                note="A machine keeps applying the policy that it received last, for a limited time."
            >
                <AmountField
                    label="At most"
                    unit="hours"
                    value={draft.freshnessHours}
                    problem={problems["freshnessHours"]}
                    onChange={value => onChange({freshnessHours: value})}
                />
            </SettingRow>
            <SettingRow
                title="Instances that do not comply"
                note="What happens when an instance fails to reach the state that the policy demands."
            >
                <div className="flex flex-wrap gap-x-6 gap-y-3">
                    <div className="grid w-full content-start gap-1.5 sm:w-60">
                        <span className="font-medium">Response</span>
                        <Select
                            aria-label="Response"
                            value={response}
                            onChange={event => onChange({response: event.target.value as Response})}
                        >
                            {(Object.keys(RESPONSES) as Response[]).map(value => (
                                <option key={value} value={value}>{RESPONSES[value]}</option>
                            ))}
                        </Select>
                    </div>
                    {response !== "continue" && (
                        <AmountField
                            label="After"
                            unit="minutes"
                            value={draft.graceMinutes}
                            problem={problems["graceMinutes"]}
                            onChange={value => onChange({graceMinutes: value})}
                        />
                    )}
                </div>
                {consequence !== undefined && <Callout tone="warning">{consequence}</Callout>}
            </SettingRow>
            {place.path !== undefined && (
                <p className="mt-3 text-note text-ink-mute">
                    The limits for lost files, for connections, and for compliance concern a whole instance. They come
                    from a policy without a path wherever there is one.
                </p>
            )}
        </Section>
    );
}
