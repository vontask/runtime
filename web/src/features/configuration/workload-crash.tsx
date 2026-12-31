import type {ReactElement} from "react";

import {Checkbox, Choice, Field, Input, type ChoiceOption} from "@/ui/field";

import {DEFAULT_PERIOD, type CrashDraft, type CrashMode} from "./workload-drafts";
import {findOrigin, isFields, type Contribution, type Origin} from "./workload-layers";
import {writePeriod} from "./workload-values";

/** Says what happens when an application exits by itself. */
export function describeCrash(policy: unknown): string {
    if (!isFields(policy)) {
        return "Always restarted";
    }

    const {restarts, periodSeconds, ignoreClean} = policy;
    const period: number = typeof periodSeconds === "number" && periodSeconds > 0 ? periodSeconds : DEFAULT_PERIOD;
    const clean: string = ignoreClean === true ? ", and left stopped after a clean exit" : "";

    if (restarts === undefined || restarts === 0) {
        return "Left stopped";
    }

    return `Restarted up to ${JSON.stringify(restarts)} ${restarts === 1 ? "time" : "times"} within `
        + `${writePeriod(period)}${clean}`;
}

interface CrashProps {
    readonly draft: CrashDraft;
    readonly problems: Readonly<Record<string, string>>;
    readonly inherited: readonly Contribution[];
    readonly onChange: (draft: CrashDraft) => void;
}

export function CrashSection({draft, problems, inherited, onChange}: CrashProps): ReactElement {
    const origin: Origin | undefined = findOrigin(inherited, ["crash"]);

    const options: readonly ChoiceOption<CrashMode>[] = origin === undefined
        ? [{value: "inherit", label: "Always restart"}, {value: "limited", label: "Limit restarts"}]
        : [
            {value: "inherit", label: "Inherit"},
            {value: "always", label: "Always restart"},
            {value: "limited", label: "Limit restarts"},
        ];

    return (
        <div className="grid gap-4">
            <Choice
                label="After a crash"
                value={draft.mode}
                options={options}
                onChange={mode => onChange({...draft, mode})}
            />
            {draft.mode !== "limited" && (
                <p className="text-ink-mute">
                    {draft.mode === "inherit" && origin !== undefined
                        ? `${describeCrash(origin.value)}, as ${origin.label} sets.`
                        : "The application is started again each time it exits by itself."}
                </p>
            )}
            {draft.mode === "limited" && (
                <>
                    <div className="grid gap-x-8 gap-y-4 sm:grid-cols-2">
                        <Field
                            label="Restarts allowed"
                            hint="The next crash leaves the application stopped until someone starts it."
                            error={problems["restarts"]}
                        >
                            {links => (
                                <Input
                                    {...links}
                                    inputMode="numeric"
                                    value={draft.restarts}
                                    onChange={event => onChange({...draft, restarts: event.target.value})}
                                />
                            )}
                        </Field>
                        <Field
                            label="Within"
                            hint={`Only crashes in this period count. The default is ${writePeriod(DEFAULT_PERIOD)}.`}
                            error={problems["period"]}
                        >
                            {links => (
                                <Input
                                    {...links}
                                    placeholder={writePeriod(DEFAULT_PERIOD)}
                                    value={draft.period}
                                    onChange={event => onChange({...draft, period: event.target.value})}
                                />
                            )}
                        </Field>
                    </div>
                    <Checkbox
                        label="Leave it stopped after a clean exit"
                        note="An exit with code 0 then counts as intended, not as a crash."
                        checked={draft.ignoreClean}
                        onChange={ignoreClean => onChange({...draft, ignoreClean})}
                    />
                </>
            )}
        </div>
    );
}
