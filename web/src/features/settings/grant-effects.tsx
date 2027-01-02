import {useId} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";

export type IncludedAccess = Schema<"IncludedAccess">;

interface ModeText {
    readonly label: string;
    readonly detail: string;
}

/** What a grant on a group does with instances that do not live there. */
export const INCLUDED_TEXT: Readonly<Record<IncludedAccess, ModeText>> = {
    approval: {label: "Later ones wait", detail: "Those included now are covered. Later ones wait for approval."},
    automatic: {label: "All, at once", detail: "Everything included is covered, including later instances."},
    none: {label: "Not covered", detail: "Nothing that is only included is covered."},
};

const MODES: readonly IncludedAccess[] = ["approval", "automatic", "none"];

interface EffectProps {
    readonly value: IncludedAccess;
    readonly role: string;
    readonly place: string;
    readonly onChange: (value: IncludedAccess) => void;
}

/** Both effects of a grant on a group beside each other, because only one of them comes with the whole role. */
export function GrantEffects({value, role, place, onChange}: EffectProps): ReactElement {
    const name: string = useId();

    return (
        <div className="grid gap-px overflow-hidden rounded-sm bg-rule inset-ring inset-ring-rule sm:grid-cols-2">
            <section className="bg-raised p-3">
                <h3 className="font-semibold">Belongs to {place}</h3>
                <p className="mt-1">The whole {role} role</p>
                <p className="mt-0.5 text-note text-ink-mute">
                    On applications and groups that live there, with their settings, and on whatever moves there later.
                </p>
            </section>
            <fieldset className="min-w-0 bg-raised p-3">
                <legend className="float-left w-full font-semibold">Only included</legend>
                <p className="clear-both pt-1">What the role allows on an instance, and never its settings</p>
                <div className="mt-1.5 grid gap-1.5">
                    {MODES.map(mode => (
                        <label key={mode} className="flex cursor-pointer items-start gap-2">
                            <input
                                type="radio"
                                name={name}
                                checked={mode === value}
                                onChange={() => onChange(mode)}
                                className="mt-1 size-3.5 shrink-0 accent-action"
                            />
                            <span>
                                {INCLUDED_TEXT[mode].label}
                                <span className="block text-note text-ink-mute">{INCLUDED_TEXT[mode].detail}</span>
                            </span>
                        </label>
                    ))}
                </div>
            </fieldset>
        </div>
    );
}
