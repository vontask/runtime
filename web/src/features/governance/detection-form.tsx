import type {ReactElement} from "react";

import {Input, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {Section} from "@/ui/page";

import {exemptsValues, isBroad, type DetectionDraft, type RuleDraft} from "./detection-settings";
import type {Problems} from "./loop-settings";
import {RuleList, RulePart} from "./rule-list";
import {OptionList, SettingRow} from "./setting-row";

const RULE_LIMIT = 100;

interface FormProps {
    readonly draft: DetectionDraft;
    readonly problems: Problems;
    readonly onChange: (change: Partial<DetectionDraft>) => void;
}

export function DetectionForm({draft, problems, onChange}: FormProps): ReactElement {
    const {intake, rules} = draft;

    return (
        <>
            <Section title="New content" note="What people enter into drafts, import, or upload.">
                <SettingRow title="When it contains a credential">
                    <OptionList
                        label="When it contains a credential"
                        value={intake}
                        options={[
                            {
                                value: "inherit",
                                label: "As the policies above decide",
                                detail: "Without any, the content is refused until somebody decides.",
                            },
                            {
                                value: "protect",
                                label: "Refuse it until somebody decides",
                                detail: "Whoever enters it stores it as a secret or confirms that it is ordinary.",
                            },
                            {
                                value: "warn",
                                label: "Only warn",
                                detail: "The value is stored as ordinary configuration, which every reader can see.",
                            },
                        ]}
                        onChange={value => onChange({intake: value})}
                    />
                </SettingRow>
            </Section>
            <Section
                title="Rules"
                note="They add to the built-in detection. All policies count, and the last rule that matches decides."
            >
                <div className="mt-3 grid gap-4">
                    <Callout>
                        Detection recognises names, formats, and random text. It is heuristic, so a file without any
                        finding can still hold a credential.
                    </Callout>
                    {problems["rules"] !== undefined && <p className="text-ink-mute">{problems["rules"]}</p>}
                    <RuleList
                        ordered
                        label="Detection rules"
                        noun="Rule"
                        rules={rules}
                        problems={problems}
                        limit={RULE_LIMIT}
                        create={(id): RuleDraft => ({
                            id,
                            pattern: "",
                            key: "",
                            treatment: "secret",
                            variable: "",
                            reason: "",
                        })}
                        onChange={value => onChange({rules: value})}
                    >
                        {(rule, update) => <RuleFields rule={rule} onChange={update} />}
                    </RuleList>
                    {exemptsValues(draft) && (
                        <Callout tone="warning">
                            Everyone who reads the configuration can read what an exception covers. Adding one needs
                            permission to declassify secrets.
                        </Callout>
                    )}
                </div>
            </Section>
        </>
    );
}

interface RuleProps {
    readonly rule: RuleDraft;
    readonly onChange: (change: Partial<RuleDraft>) => void;
}

function RuleFields({rule, onChange}: RuleProps): ReactElement {
    const {pattern, key, treatment, variable, reason} = rule;

    return (
        <div className="grid gap-2 sm:grid-cols-2">
            <RulePart label="File or pattern">
                <Input
                    code
                    placeholder="config/*.yml"
                    value={pattern}
                    onChange={event => onChange({pattern: event.target.value})}
                />
            </RulePart>
            <RulePart label="Key, or empty for the whole file">
                <Input
                    code
                    placeholder="database.password"
                    value={key}
                    onChange={event => onChange({key: event.target.value})}
                />
            </RulePart>
            <RulePart label="Treatment">
                <Select
                    value={treatment}
                    onChange={event => onChange({treatment: event.target.value as RuleDraft["treatment"]})}
                >
                    <option value="secret">Always a credential</option>
                    <option value="ordinary">Not a credential</option>
                </Select>
            </RulePart>
            {treatment === "secret" && (
                <RulePart label="Variable (optional)">
                    <Input
                        code
                        placeholder="database.password"
                        maxLength={255}
                        value={variable}
                        onChange={event => onChange({variable: event.target.value})}
                    />
                </RulePart>
            )}
            <RulePart label="Reason" wide={treatment === "secret"}>
                <Input
                    placeholder="Reason"
                    maxLength={500}
                    value={reason}
                    onChange={event => onChange({reason: event.target.value})}
                />
            </RulePart>
            {treatment === "ordinary" && isBroad(rule) && (
                <p className="text-note text-ink-mute sm:col-span-2">
                    Values that are certain to be credentials stay protected, because this rule contains a wildcard.
                </p>
            )}
        </div>
    );
}
