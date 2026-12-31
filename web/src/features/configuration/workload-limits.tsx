import type {ReactElement} from "react";

import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";

import {LIMIT_FORMATS, LIMIT_NAMES, type LimitName, type LimitsDraft} from "./workload-drafts";
import {findOrigin, isFields, resolveWorkload, type Contribution, type Origin} from "./workload-layers";

interface Description {
    readonly label: string;
    readonly example: string;
    /** What applies as long as no layer sets a limit. */
    readonly absent: string;
}

const DESCRIPTIONS: Readonly<Record<LimitName, Description>> = {
    memoryBytes: {label: "Memory", example: "4 GiB", absent: "Unlimited unless a limit is set."},
    cpuMillis: {label: "CPU cores", example: "1.5", absent: "Unlimited unless a limit is set."},
    diskBytes: {
        label: "Disk space",
        example: "20 GiB",
        absent: "Unlimited unless a limit is set. An application that exceeds its limit is stopped.",
    },
    processes: {label: "Processes and threads", example: "4096", absent: "Up to 2048 unless another limit is set."},
    swapBytes: {label: "Swap", example: "1 GiB", absent: "None unless set. It is added to the memory limit."},
    ioWeight: {
        label: "Disk priority",
        example: "100",
        absent: "From 10 to 1000. It matters only while applications compete for the same disk.",
    },
};

export function formatLimit(name: LimitName, value: unknown): string {
    const text: string = typeof value === "number" ? LIMIT_FORMATS[name].write(value) : JSON.stringify(value);

    return name === "cpuMillis" ? `${text} ${text === "1" ? "core" : "cores"}` : text;
}

/** Without a limit of its own, an application may use as much memory and CPU as it reserves. */
function describeAbsence(name: LimitName, contributions: readonly Contribution[]): string {
    const {resources} = resolveWorkload(contributions);
    const reserved: unknown = isFields(resources) ? resources[name] : undefined;

    return (name === "memoryBytes" || name === "cpuMillis") && typeof reserved === "number" && reserved > 0
        ? `Limited to the ${formatLimit(name, reserved)} it reserves unless a limit is set.`
        : DESCRIPTIONS[name].absent;
}

interface LimitsProps {
    readonly draft: LimitsDraft;
    readonly problems: Readonly<Record<string, string>>;
    readonly inherited: readonly Contribution[];
    readonly onChange: (draft: LimitsDraft) => void;
}

export function LimitsSection({draft, problems, inherited, onChange}: LimitsProps): ReactElement {
    return (
        <div className="grid gap-x-8 gap-y-4 sm:grid-cols-2">
            {LIMIT_NAMES.map(name => {
                const {label, example} = DESCRIPTIONS[name];
                const origin: Origin | undefined = findOrigin(inherited, ["limits", name]);
                const text: string | null = draft[name];
                const removed: boolean = text === null;
                const value: string = origin === undefined ? "" : formatLimit(name, origin.value);

                const hint: string = origin === undefined
                    ? describeAbsence(name, inherited)
                    : `${origin.label} sets ${value}${removed ? ", and this layer removes that limit" : ""}.`;

                return (
                    <Field key={name} label={label} hint={hint} error={problems[name]}>
                        {links => (
                            <div className="flex items-center gap-1">
                                <Input
                                    {...links}
                                    className="min-w-0 flex-1"
                                    disabled={removed}
                                    placeholder={removed ? "Removed" : value === "" ? `Such as ${example}` : value}
                                    value={text ?? ""}
                                    onChange={event => onChange({...draft, [name]: event.target.value})}
                                />
                                {(origin !== undefined || removed) && (
                                    <Button
                                        tone="quiet"
                                        aria-label={removed ? `Inherit ${label}` : `Remove the limit for ${label}`}
                                        onClick={() => onChange({...draft, [name]: removed ? "" : null})}
                                    >
                                        {removed ? "Inherit" : "Remove"}
                                    </Button>
                                )}
                            </div>
                        )}
                    </Field>
                );
            })}
        </div>
    );
}
