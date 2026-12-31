import {useId} from "react";
import type {
    InputHTMLAttributes,
    ReactElement,
    ReactNode,
    Ref,
    SelectHTMLAttributes,
    TextareaHTMLAttributes,
} from "react";

import {Icon} from "./icon";

const CONTROL = "w-full rounded-sm bg-raised text-ink inset-ring inset-ring-edge placeholder:text-ink-mute "
    + "focus-visible:inset-ring-2 focus-visible:inset-ring-here focus-visible:outline-none "
    + "aria-invalid:inset-ring-fail disabled:bg-sunk disabled:text-ink-mute";

interface FieldProps {
    readonly label: string;
    readonly hint?: ReactNode;
    readonly error?: string | undefined;
    readonly children: (attributes: FieldLinks) => ReactNode;
}

export interface FieldLinks {
    readonly id: string;
    readonly "aria-describedby": string | undefined;
    readonly "aria-invalid": boolean | undefined;
}

export function Field({label, hint, error, children}: FieldProps): ReactElement {
    const id: string = useId();
    const described: boolean = error !== undefined || hint !== undefined;

    const links: FieldLinks = {
        id,
        "aria-describedby": described ? `${id}-note` : undefined,
        "aria-invalid": error === undefined ? undefined : true,
    };

    return (
        <div className="grid content-start gap-1.5">
            <label htmlFor={id} className="font-medium">{label}</label>
            {children(links)}
            {described && (
                <p id={`${id}-note`} className={`text-note ${error === undefined ? "text-ink-mute" : "text-fail"}`}>
                    {error ?? hint}
                </p>
            )}
        </div>
    );
}

interface InputProps extends InputHTMLAttributes<HTMLInputElement> {
    readonly code?: boolean;
    readonly ref?: Ref<HTMLInputElement>;
}

export function Input({code = false, className, ...rest}: InputProps): ReactElement {
    return (
        <input
            autoComplete="off"
            spellCheck={!code}
            className={`${CONTROL} h-9 px-2.5 ${code ? "font-mono text-code" : ""} ${className ?? ""}`}
            {...rest}
        />
    );
}

interface TextareaProps extends TextareaHTMLAttributes<HTMLTextAreaElement> {
    readonly code?: boolean;
}

export function Textarea({code = false, className, ...rest}: TextareaProps): ReactElement {
    return (
        <textarea
            spellCheck={!code}
            className={`${CONTROL} px-2.5 py-2 ${code ? "font-mono text-code" : ""} ${className ?? ""}`}
            {...rest}
        />
    );
}

export function Select({className, children, ...rest}: SelectHTMLAttributes<HTMLSelectElement>): ReactElement {
    return (
        <span className={`relative inline-flex w-full ${className ?? ""}`}>
            <select className={`${CONTROL} h-9 appearance-none truncate pr-8 pl-2.5`} {...rest}>
                {children}
            </select>
            <Icon name="down" className="pointer-events-none absolute top-1/2 right-2.5 -translate-y-1/2 text-ink-mute" />
        </span>
    );
}

interface CheckboxProps {
    readonly label: ReactNode;
    readonly note?: ReactNode;
    readonly checked: boolean;
    readonly disabled?: boolean;
    readonly onChange: (checked: boolean) => void;
}

export function Checkbox({label, note, checked, disabled = false, onChange}: CheckboxProps): ReactElement {
    return (
        <label className="flex cursor-pointer items-start gap-2.5 py-0.5 has-disabled:cursor-not-allowed has-disabled:text-ink-mute">
            <span className="relative mt-[3px] grid size-4 shrink-0 place-items-center">
                <input
                    type="checkbox"
                    checked={checked}
                    disabled={disabled}
                    onChange={event => onChange(event.target.checked)}
                    className="peer size-4 appearance-none rounded-xs bg-raised inset-ring inset-ring-edge checked:bg-action checked:inset-ring-action"
                />
                <Icon name="check" size={12} className="pointer-events-none absolute hidden text-on-action peer-checked:block" />
            </span>
            <span>
                {label}
                {note !== undefined && <span className="block text-note text-ink-mute">{note}</span>}
            </span>
        </label>
    );
}

interface ChoiceProps<Value extends string> {
    readonly label: string;
    readonly value: Value;
    readonly options: readonly ChoiceOption<Value>[];
    readonly onChange: (value: Value) => void;
}

export interface ChoiceOption<Value extends string> {
    readonly value: Value;
    readonly label: string;
}

/** A small set of mutually exclusive options. Native radios supply arrow-key movement. */
export function Choice<Value extends string>({label, value, options, onChange}: ChoiceProps<Value>): ReactElement {
    const name: string = useId();

    return (
        <fieldset className="inline-flex max-w-full justify-self-start overflow-x-auto rounded-sm bg-sunk p-0.5 inset-ring inset-ring-rule">
            <legend className="sr-only">{label}</legend>
            {options.map(option => (
                <label
                    key={option.value}
                    className="relative flex h-7 cursor-pointer items-center rounded-xs px-2.5 text-note font-medium whitespace-nowrap text-ink-soft hover:text-ink has-checked:bg-raised has-checked:text-ink has-checked:inset-ring has-checked:inset-ring-edge/70 has-focus-visible:outline-2 has-focus-visible:outline-here pointer-coarse:h-9"
                >
                    <input
                        type="radio"
                        name={name}
                        checked={option.value === value}
                        onChange={() => onChange(option.value)}
                        className="sr-only"
                    />
                    {option.label}
                </label>
            ))}
        </fieldset>
    );
}
