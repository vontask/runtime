import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";
import {DRIFTS, MODES} from "@/features/loop/loop-text";
import {DataTable, type Column} from "@/ui/data-table";

import {traceSettings, type SettingName} from "./loop-settings";
import {PolicyPlace} from "./policy-place";

type Settings = Schema<"LoopSettings">;

const LABELS: Readonly<Record<SettingName, string>> = {
    mode: "When a file changes",
    drift: "The running file until then",
    destination: "Written to",
    apply: "Published changes",
    credentials: "Credentials",
    representation: "Form of a change",
    assets: "Binaries",
    settleSeconds: "Unfinished edits",
    volatile: "Keys that change by themselves",
    churn: "Files that never settle",
    loss: "Sudden loss of files",
    freshnessHours: "Machines without a connection",
    noncompliance: "Instances that do not comply",
};

const RESPONSES: Readonly<Record<Schema<"LoopResponse">, string>> = {
    continue: "Nothing happens",
    escalate: "Raises an alert",
    quarantine: "Quarantines the instance",
    shutdown: "Stops the instance",
};

function describeLimit({toleranceMinutes, followUp}: Settings): string {
    if (toleranceMinutes === undefined) {
        return "";
    }

    return ` for ${countNoun(toleranceMinutes, "minute")}, then `
        + (followUp === "restore" ? "restores the published content" : "raises an alert");
}

/** The value of a setting in words. Values that the response leaves out read as unset. */
export function writeSetting(name: SettingName, settings: Settings): string {
    const {mode, drift, settleSeconds, churn, loss, freshnessHours, noncompliance} = settings;

    switch (name) {
        case "mode":
            return mode === undefined ? "" : MODES[mode].label;
        case "drift":
            return drift === undefined ? "" : `${DRIFTS[drift].label}${describeLimit(settings)}`;
        case "destination":
            return settings.destination === "application" ? "Every environment" : "The instance’s environment";
        case "apply":
            return settings.apply === "live" ? "Applied without a restart" : "Wait for a deployment";
        case "credentials":
            return settings.credentials === "adopt" ? "Adopted as secrets" : "Kept on the machine";
        case "representation":
            return settings.representation === "file" ? "The whole file" : "Only the changed keys";
        case "assets":
            return settings.assets === true ? "Included" : "Left out";
        case "settleSeconds":
            return `Used after ${countNoun(settleSeconds ?? 0, "second")} without a change`;
        case "volatile":
            return (settings.volatile ?? []).length === 0
                ? "None"
                : (settings.volatile ?? []).map(({path, key}) => `${path}: ${key.join(".")}`).join(", ");
        case "churn":
            return churn === undefined
                ? ""
                : `After ${countNoun(churn.changes, "change")} within ${countNoun(churn.windowMinutes, "minute")}, `
                    + `once every ${countNoun(churn.quietMinutes, "minute")}`;
        case "loss":
            return loss === undefined
                ? ""
                : `Pauses once ${countNoun(loss.files, "file")} and ${loss.percent} percent are missing`;
        case "freshnessHours":
            return `Keep the policy for ${countNoun(freshnessHours ?? 0, "hour")}`;
        case "noncompliance":
            return noncompliance === undefined
                ? ""
                : `${RESPONSES[noncompliance.action]}${noncompliance.afterMinutes === undefined
                    ? ""
                    : ` after ${countNoun(noncompliance.afterMinutes, "minute")}`}`;
    }
}

interface SettingLine {
    readonly key: string;
    readonly label: string;
    readonly value: string;
    readonly policies: readonly Schema<"Policy">[];
    readonly mandatory: boolean;
}

const COLUMNS: readonly Column<SettingLine>[] = [
    {key: "setting", label: "Setting", render: ({label}) => <span className="font-medium">{label}</span>},
    {key: "value", label: "Value", render: ({value}) => <span className="break-words">{value}</span>},
    {
        key: "source",
        label: "Decided by",
        render: ({policies, mandatory}) => (
            <>
                {policies.map(policy => <span key={policy.id} className="block"><PolicyPlace policy={policy} /></span>)}
                {mandatory && <span className="block text-note text-ink-mute">Mandatory</span>}
            </>
        ),
    },
];

/** Every setting in effect with the policy that decides it. */
export function LoopTable({effective}: {readonly effective: Schema<"EffectivePolicy">}): ReactElement | null {
    const {loop, sources} = effective;

    if (loop === undefined) {
        return null;
    }

    const rules: number = loop.discovery?.rules.length ?? 0;

    const lines: readonly SettingLine[] = [
        ...traceSettings(effective).map(({name, policy, mandatory}) => ({
            key: name,
            label: LABELS[name],
            value: writeSetting(name, loop),
            policies: policy === undefined ? [] : [policy],
            mandatory,
        })),
        {
            key: "discovery",
            label: "Files outside the configuration",
            value: rules === 0 ? "Not searched" : countNoun(rules, "rule"),
            policies: sources
                .map(({policy}) => policy)
                .filter(({settings}) => (settings.loop?.discovery?.rules.length ?? 0) > 0),
            mandatory: false,
        },
    ];

    return (
        <DataTable
            label="Live change settings in effect"
            rows={lines}
            columns={COLUMNS}
            identify={({key}) => key}
            describe={({label}) => label}
        />
    );
}
