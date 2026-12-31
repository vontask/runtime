import {useId} from "react";
import type {ReactElement, ReactNode} from "react";

import {Input} from "@/ui/field";

interface RowProps {
    readonly title: string;
    readonly note?: ReactNode;
    readonly children: ReactNode;
}

/** One question of a long form, with its explanation beside the controls that answer it. */
export function SettingRow({title, note, children}: RowProps): ReactElement {
    const id: string = useId();

    return (
        <div
            role="group"
            aria-labelledby={id}
            className="grid gap-x-10 gap-y-3 border-b border-rule py-5 lg:grid-cols-[17rem_minmax(0,1fr)]"
        >
            <div>
                <h3 id={id} className="font-medium">{title}</h3>
                {note !== undefined && <p className="mt-0.5 max-w-prose text-note text-ink-mute">{note}</p>}
            </div>
            <div className="grid min-w-0 max-w-2xl content-start gap-4">{children}</div>
        </div>
    );
}

interface OptionProps<Value extends string> {
    readonly label: string;
    readonly value: Value;
    readonly options: readonly DetailedOption<Value>[];
    readonly onChange: (value: Value) => void;
}

export interface DetailedOption<Value extends string> {
    readonly value: Value;
    readonly label: string;
    readonly detail: string;
}

/** Mutually exclusive options that need a sentence each. */
export function OptionList<Value extends string>(props: OptionProps<Value>): ReactElement {
    const {label, value, options, onChange} = props;
    const name: string = useId();

    return (
        <fieldset className="grid">
            <legend className="sr-only">{label}</legend>
            {options.map(option => (
                <label
                    key={option.value}
                    className="flex cursor-pointer items-start gap-3 rounded-sm px-3 py-2 hover:bg-hover has-checked:bg-sunk has-focus-visible:outline-2 has-focus-visible:outline-here"
                >
                    <input
                        type="radio"
                        name={name}
                        checked={option.value === value}
                        onChange={() => onChange(option.value)}
                        className="mt-[3px] size-4 shrink-0 appearance-none rounded-full bg-raised inset-ring inset-ring-edge outline-none checked:inset-ring-[5px] checked:inset-ring-action"
                    />
                    <span>
                        <span className="font-medium">{option.label}</span>
                        <span className="block text-ink-soft">{option.detail}</span>
                    </span>
                </label>
            ))}
        </fieldset>
    );
}

interface AmountProps {
    readonly label: string;
    readonly unit: string;
    readonly value: string;
    readonly problem: string | undefined;
    readonly onChange: (value: string) => void;
}

/** A number with its unit beside it. */
export function AmountField({label, unit, value, problem, onChange}: AmountProps): ReactElement {
    const id: string = useId();

    return (
        <div className="grid content-start gap-1.5">
            <label htmlFor={id} className="font-medium">{label}</label>
            <span className="flex items-center gap-2">
                <span className="w-24">
                    <Input
                        id={id}
                        inputMode="numeric"
                        value={value}
                        aria-invalid={problem === undefined ? undefined : true}
                        aria-describedby={problem === undefined ? `${id}-unit` : `${id}-unit ${id}-problem`}
                        onChange={event => onChange(event.target.value)}
                    />
                </span>
                <span id={`${id}-unit`} className="text-ink-soft">{unit}</span>
            </span>
            {problem !== undefined && <p id={`${id}-problem`} className="text-note text-fail">{problem}</p>}
        </div>
    );
}
