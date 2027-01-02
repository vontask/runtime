import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";
import {DRIFTS, MODES} from "@/features/loop/loop-text";
import {Checkbox, Choice, Input, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {Section} from "@/ui/page";

import {
    choosesDrift,
    layerRules,
    type DiscoveryDraft,
    type DiscoveryEffect,
    type LoopDraft,
    type Problems,
    type RulePlace,
    type VolatileDraft,
} from "./loop-settings";
import {PolicyPlace} from "./policy-place";
import {RuleList, RulePart} from "./rule-list";
import {RuleTest} from "./rule-test";
import {SafeguardSection} from "./safeguard-section";
import {AmountField, OptionList, SettingRow, type DetailedOption} from "./setting-row";

const DISCOVERY_LIMIT = 100;

const VOLATILE_LIMIT = 50;

const EFFECTS: Readonly<Record<DiscoveryEffect, string>> = {
    content: "List with text",
    list: "List only",
    adopt: "Import automatically",
    exclude: "Leave out",
};

function listOptions<Value extends string>(
    texts: Readonly<Record<Value, {readonly label: string; readonly detail: string}>>,
): readonly DetailedOption<Value>[] {
    return (Object.keys(texts) as Value[]).map(value => ({value, ...texts[value]}));
}

export interface FormProps {
    readonly draft: LoopDraft;
    readonly problems: Problems;
    readonly place: RulePlace;
    /** The policies in effect at the place, the most specific first. */
    readonly sources: readonly Schema<"PolicySource">[];
    readonly ownId: string | undefined;
    readonly onChange: (change: Partial<LoopDraft>) => void;
}

export function LoopForm(props: FormProps): ReactElement {
    return (
        <>
            <HandlingSection {...props} />
            <PublicationSection {...props} />
            <VolatileSection {...props} />
            <DiscoverySection {...props} />
            <SafeguardSection {...props} />
        </>
    );
}

function HandlingSection({draft, problems, sources, ownId, onChange}: FormProps): ReactElement {
    const {mode, drift} = draft;
    const imposed = sources.findLast(({policy}) => policy.settings.mandatory && policy.id !== ownId)?.policy;

    return (
        <Section title="When a managed file changes" note="Decides about the change, and about the file until then.">
            {imposed !== undefined && (
                <Callout tone="warning">
                    The mandatory policy of <PolicyPlace policy={imposed} /> fixes these settings here. Other values are
                    refused.
                </Callout>
            )}
            <SettingRow title="The change" note="Edits on the machine and through the file manager count alike.">
                <OptionList
                    label="The change"
                    value={mode}
                    options={listOptions(MODES)}
                    onChange={value => onChange({mode: value})}
                />
                {mode === "direct" && (
                    <Callout tone="warning">
                        Whoever can write to a running instance can then change the configuration without a review by
                        another person. Runtime still refuses anything that validation or a mandatory policy forbids.
                    </Callout>
                )}
            </SettingRow>
            {choosesDrift(mode) && (
                <SettingRow title="The running file" note="Until the change has been approved.">
                    <OptionList
                        label="The running file"
                        value={drift}
                        options={listOptions(DRIFTS)}
                        onChange={value => onChange({drift: value})}
                    />
                    {drift === "tolerate" && <ToleranceField draft={draft} problems={problems} onChange={onChange} />}
                </SettingRow>
            )}
        </Section>
    );
}

function ToleranceField({draft, problems, onChange}: Pick<FormProps, "draft" | "problems" | "onChange">): ReactElement {
    const {limited, toleranceMinutes, followUp} = draft;

    return (
        <div className="grid gap-3 px-3">
            <Checkbox
                label="Limit how long it may stay"
                checked={limited}
                onChange={value => onChange({limited: value})}
            />
            {limited && (
                <div className="flex flex-wrap gap-x-6 gap-y-3 pl-6.5">
                    <AmountField
                        label="At most"
                        unit="minutes"
                        value={toleranceMinutes}
                        problem={problems["toleranceMinutes"]}
                        onChange={value => onChange({toleranceMinutes: value})}
                    />
                    <div className="grid content-start gap-1.5">
                        <span className="font-medium">Afterwards</span>
                        <Choice
                            label="Afterwards"
                            value={followUp}
                            options={[
                                {value: "escalate", label: "Raise an alert"},
                                {value: "restore", label: "Restore the file"},
                            ]}
                            onChange={value => onChange({followUp: value})}
                        />
                    </div>
                </div>
            )}
        </div>
    );
}

function PublicationSection({draft, problems, onChange}: FormProps): ReactElement | null {
    const {destination, apply, credentials, representation, assets, mode} = draft;

    if (mode === "disabled") {
        return null;
    }

    return (
        <Section title="Publication" note="What is written into the configuration, and what follows from it.">
            <SettingRow title="Destination" note="Always the application’s own configuration, never that of a group.">
                <Choice
                    label="Destination"
                    value={destination}
                    options={[
                        {value: "environment", label: "The instance’s environment"},
                        {value: "application", label: "Every environment"},
                    ]}
                    onChange={value => onChange({destination: value})}
                />
                {destination === "application" && (
                    <Callout>
                        A change made in one environment then reaches all others with their next deployment.
                    </Callout>
                )}
            </SettingRow>
            <SettingRow title="Credentials" note="Values that detection recognises as passwords, tokens, or keys.">
                <OptionList
                    label="Credentials"
                    value={credentials}
                    options={[
                        {
                            value: "protect",
                            label: "Keep them on the machine",
                            detail: "The value is withheld until somebody decides about it.",
                        },
                        {
                            value: "adopt",
                            label: "Adopt them as secrets",
                            detail: "Runtime stores the value as a secret, and the file refers to it.",
                        },
                    ]}
                    onChange={value => onChange({credentials: value})}
                />
                {credentials === "adopt" && (
                    <Callout tone="warning">
                        Credentials then leave the machine and are stored encrypted, without a person looking at them
                        first. Detection is heuristic. It can miss a credential, and it can take an ordinary value for
                        one.
                    </Callout>
                )}
                {problems["credentials"] !== undefined && <p className="text-fail">{problems["credentials"]}</p>}
            </SettingRow>
            <SettingRow
                title="Published changes"
                note="Whether running instances receive a new revision without a deployment."
            >
                <Choice
                    label="Published changes"
                    value={apply}
                    options={[
                        {value: "manual", label: "Wait for a deployment"},
                        {value: "live", label: "Apply without a restart"},
                    ]}
                    onChange={value => onChange({apply: value})}
                />
                {apply === "live" && (
                    <Callout>
                        Changed files are written while the application runs. The application only notices them if it
                        watches its files, so check that before you rely on this.
                    </Callout>
                )}
            </SettingRow>
            <SettingRow
                title="Form of a change"
                note={representation === "patch"
                    ? "Every other key keeps following the groups above. Files without a known structure are always "
                        + "taken whole."
                    : "The application stops inheriting the file, so later changes above no longer reach it."}
            >
                <Choice
                    label="Form of a change"
                    value={representation}
                    options={[
                        {value: "patch", label: "Only the changed keys"},
                        {value: "file", label: "The whole file"},
                    ]}
                    onChange={value => onChange({representation: value})}
                />
                <Checkbox
                    label="Include plugins and other binaries"
                    note={"Uploads a changed binary to asset storage and treats it like other changes once it has been "
                        + "checked. Two versions are never merged, and one under a new file name always needs approval."}
                    checked={assets}
                    onChange={value => onChange({assets: value})}
                />
            </SettingRow>
        </Section>
    );
}

function VolatileSection({draft, problems, onChange}: FormProps): ReactElement | null {
    if (draft.mode === "disabled") {
        return null;
    }

    return (
        <Section
            title="Keys that change by themselves"
            note="Counters, timestamps, and generated IDs that the application writes. They never count as a change."
        >
            <RuleList
                label="Keys that change by themselves"
                noun="Key"
                rules={draft.volatile}
                problems={problems}
                limit={VOLATILE_LIMIT}
                create={(id): VolatileDraft => ({id, path: "", key: "", reason: ""})}
                onChange={value => onChange({volatile: value})}
            >
                {(rule, update) => (
                    <div className="grid gap-2 sm:grid-cols-2">
                        <RulePart label="File or pattern">
                            <Input
                                code
                                placeholder="config/*.yml"
                                value={rule.path}
                                onChange={event => update({path: event.target.value})}
                            />
                        </RulePart>
                        <RulePart label="Key, with dots between its fields">
                            <Input
                                code
                                placeholder="statistics.lastSeen"
                                value={rule.key}
                                onChange={event => update({key: event.target.value})}
                            />
                        </RulePart>
                        <RulePart label="Reason" wide>
                            <Input
                                placeholder="Why it changes by itself"
                                maxLength={500}
                                value={rule.reason}
                                onChange={event => update({reason: event.target.value})}
                            />
                        </RulePart>
                    </div>
                )}
            </RuleList>
        </Section>
    );
}

function describeInherited(count: number, final: number): string {
    const verb: string = count === 1 ? "counts" : "count";
    const subject: string = `${countNoun(count, "rule")} of other policies ${verb} here as well.`;

    if (final === 0) {
        return `${subject} The rules below come after ${count === 1 ? "it" : "them"}.`;
    }

    return `${subject} ${countNoun(final, "mandatory exclusion")} cannot be undone below.`;
}

function describeAdoption(mode: LoopDraft["mode"]): string {
    switch (mode) {
        case "direct":
            return "New files that match an import rule are published without a person seeing them.";
        case "proposal":
            return "New files that match an import rule are added to Loop’s proposal.";
        default:
            return "New files that match an import rule are only imported where the mode is direct or proposal.";
    }
}

function DiscoverySection({draft, problems, place, sources, ownId, onChange}: FormProps): ReactElement {
    const [decisive, setDecisiveRule] = useState<string>();
    const {before, after} = layerRules(sources, ownId);
    const {discovery} = draft;
    const inherited: number = before.length + after.length;
    const limited: boolean = place.path !== undefined && discovery.length === 0;

    return (
        <Section
            title="Files that Runtime does not manage"
            note="Files on instances that match these rules are listed. The last rule that matches decides."
        >
            {limited && <p className="py-2 text-ink-mute">A policy limited to a path cannot have discovery rules.</p>}
            {!limited && (
                <div className="mt-3 grid gap-4">
                    {inherited > 0 && (
                        <p className="text-ink-soft">{describeInherited(inherited, after.length)}</p>
                    )}
                    {problems["discovery"] !== undefined && <p className="text-fail">{problems["discovery"]}</p>}
                    <RuleList
                        ordered
                        label="Discovery rules"
                        noun="Rule"
                        rules={discovery}
                        problems={problems}
                        decisive={decisive}
                        limit={DISCOVERY_LIMIT}
                        create={(id): DiscoveryDraft => ({id, pattern: "", effect: "content"})}
                        onChange={value => {
                            setDecisiveRule(undefined);
                            onChange({discovery: value});
                        }}
                    >
                        {(rule, update) => (
                            <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_11rem]">
                                <Input
                                    code
                                    aria-label="Pattern"
                                    placeholder="plugins/**"
                                    value={rule.pattern}
                                    onChange={event => update({pattern: event.target.value})}
                                />
                                <Select
                                    aria-label="What happens to matching files"
                                    value={rule.effect}
                                    onChange={event => update({effect: event.target.value as DiscoveryEffect})}
                                >
                                    {(Object.keys(EFFECTS) as DiscoveryEffect[]).map(effect => (
                                        <option key={effect} value={effect}>{EFFECTS[effect]}</option>
                                    ))}
                                </Select>
                            </div>
                        )}
                    </RuleList>
                    {discovery.some(({effect}) => effect === "adopt") && (
                        <Callout tone="warning">
                            {describeAdoption(draft.mode)} Whoever can write to an instance can then add files to the
                            application’s configuration. Files with credentials, databases, logs, worlds, paths that
                            somebody removed or dismissed, and more than 50 new files at once still wait for a person.
                        </Callout>
                    )}
                    {discovery.length + inherited > 0 && (
                        <RuleTest rules={discovery} before={before} after={after} onDecide={setDecisiveRule} />
                    )}
                </div>
            )}
        </Section>
    );
}
