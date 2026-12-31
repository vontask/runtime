import type {ReactElement} from "react";

import {Choice, Field, Input, type ChoiceOption} from "@/ui/field";

import {describeStop, type StopDraft, type StopMode} from "./procedure-drafts";
import {findOrigin, type Contribution, type Origin} from "./workload-layers";
import {writePeriod} from "./workload-values";

interface StopProps {
    readonly draft: StopDraft;
    /** How long the application may take. Empty text inherits it. */
    readonly wait: string;
    readonly problems: Readonly<Record<string, string>>;
    readonly inherited: readonly Contribution[];
    readonly onChange: (draft: StopDraft) => void;
    readonly onWait: (wait: string) => void;
}

export function StopSection({draft, wait, problems, inherited, onChange, onWait}: StopProps): ReactElement {
    const origin: Origin | undefined = findOrigin(inherited, ["stop"]);
    const period: Origin | undefined = findOrigin(inherited, ["stopSeconds"]);
    const usual: string | undefined = typeof period?.value === "number" ? writePeriod(period.value) : undefined;

    const options: readonly ChoiceOption<StopMode>[] = [
        ...(origin === undefined
            ? [{value: "inherit", label: "Signal of the image"} as const]
            : [
                {value: "inherit", label: "Inherit"} as const,
                {value: "default", label: "Signal of the image"} as const,
            ]),
        {value: "signal", label: "Another signal"},
        {value: "input", label: "Console command"},
    ];

    return (
        <div className="grid grid-cols-[minmax(0,1fr)] gap-4">
            <Choice
                label="How it is asked to stop"
                value={draft.mode}
                options={options}
                onChange={mode => onChange({...draft, mode})}
            />
            {(draft.mode === "inherit" || draft.mode === "default") && (
                <p className="break-words text-ink-mute">
                    {draft.mode === "inherit" && origin !== undefined
                        ? `${describeStop(origin.value)}, as ${origin.label} sets.`
                        : "The application receives the stop signal that its image declares, which is usually SIGTERM."}
                </p>
            )}
            <div className="grid gap-x-8 gap-y-4 sm:grid-cols-2">
                {draft.mode === "signal" && (
                    <Field
                        label="Signal"
                        hint="Some programs save their data only on a particular signal, such as SIGINT."
                        error={problems["signal"]}
                    >
                        {links => (
                            <Input
                                {...links}
                                code
                                placeholder="SIGINT"
                                value={draft.signal}
                                onChange={event => onChange({...draft, signal: event.target.value})}
                            />
                        )}
                    </Field>
                )}
                {draft.mode === "input" && (
                    <Field
                        label="Command"
                        hint="Written to the console of the application, as if somebody had typed it."
                        error={problems["input"]}
                    >
                        {links => (
                            <Input
                                {...links}
                                code
                                placeholder="stop"
                                value={draft.input}
                                onChange={event => onChange({...draft, input: event.target.value})}
                            />
                        )}
                    </Field>
                )}
                <Field
                    label="Time to stop"
                    hint={usual === undefined || period === undefined
                        ? "The application is ended by force afterwards. Leave it empty to let the provider decide."
                        : `The application is ended by force afterwards. ${period.label} sets ${usual}.`}
                    error={problems["wait"]}
                >
                    {links => (
                        <Input
                            {...links}
                            placeholder={usual ?? "30 s"}
                            value={wait}
                            onChange={event => onWait(event.target.value)}
                        />
                    )}
                </Field>
            </div>
        </div>
    );
}
