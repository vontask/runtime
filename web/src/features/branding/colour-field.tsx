import type {ReactElement} from "react";

import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";

import {
    DEFAULT_ACCENT,
    contrastRatio,
    parseHex,
    tokenStyle,
    type ColourScheme,
    type DerivedScheme,
} from "./tokens";

interface ColourFieldProps {
    readonly scheme: ColourScheme;
    readonly label: string;
    readonly hint?: string;
    readonly value: string;
    readonly custom: boolean;
    readonly derived: DerivedScheme | undefined;
    readonly note: string | undefined;
    readonly error: string | undefined;
    readonly onValue: (value: string) => void;
    readonly onReset: () => void;
}

const SCHEME_LABELS: Readonly<Record<ColourScheme, string>> = {light: "light", dark: "dark"};

/** A colour picker with its hexadecimal value, contrast readings, and a way back to the product default. */
export function ColourField(props: ColourFieldProps): ReactElement {
    const {scheme, label, hint, value, custom, derived, note, error, onValue, onReset} = props;
    const picker: string = parseHex(value) === undefined ? DEFAULT_ACCENT : value.trim().toLowerCase();
    const tokens = derived?.tokens;

    const buttonRatio: number = tokens === undefined
        ? 1
        : contrastRatio(tokens["--action"], tokens["--on-action"]);

    const linkRatio: number = tokens === undefined
        ? 1
        : contrastRatio(tokens["--here"], tokens["--here-wash"]);

    return (
        <div className="grid gap-2.5">
            <Field label={label} hint={hint} error={error}>
                {links => (
                    <div className="flex flex-wrap items-center gap-2">
                        <input
                            type="color"
                            aria-label={`Pick the ${SCHEME_LABELS[scheme]} accent colour`}
                            value={picker}
                            onChange={event => onValue(event.target.value)}
                            className="size-9 shrink-0 cursor-pointer rounded-sm bg-raised p-1 inset-ring inset-ring-edge"
                        />
                        <Input
                            {...links}
                            code
                            className="w-28"
                            maxLength={7}
                            value={value}
                            onChange={event => onValue(event.target.value)}
                        />
                        <Button small tone="quiet" disabled={!custom} onClick={onReset}>Use default</Button>
                        <span className="text-note text-ink-mute">
                            {custom ? "Custom colour" : "Product default"}
                        </span>
                    </div>
                )}
            </Field>
            <div className="grid gap-2 rounded-sm bg-sunk p-2.5 text-note sm:grid-cols-2">
                <div className="flex items-center gap-2" style={tokenStyle(tokens)}>
                    <span className="grid h-6 w-14 shrink-0 place-items-center rounded-xs bg-action text-tiny font-medium text-on-action">
                        Sign in
                    </span>
                    <span className="min-w-0">
                        Button text <strong className="font-medium whitespace-nowrap">{buttonRatio.toFixed(1)} : 1</strong>
                    </span>
                </div>
                <div className="flex items-center gap-2" style={tokenStyle(tokens)}>
                    <span className="grid h-6 w-14 shrink-0 place-items-center rounded-xs bg-here-wash text-tiny font-medium text-here">
                        Link
                    </span>
                    <span className="min-w-0">
                        Link contrast <strong className="font-medium whitespace-nowrap">{linkRatio.toFixed(1)} : 1</strong>
                    </span>
                </div>
            </div>
            {note !== undefined && <p className="text-note text-ink-soft" role="status">{note}</p>}
        </div>
    );
}
