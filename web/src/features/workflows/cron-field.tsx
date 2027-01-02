import type {ReactElement} from "react";

import {Field, Input, Select} from "@/ui/field";

import {describeCron} from "./workflow-text";

const EXAMPLES: readonly string[] = ["0 * * * *", "0 3 * * *", "0 3 * * 1", "0 3 1 * *"];

interface CronProps {
    readonly value: string;
    readonly onChange: (cron: string) => void;
}

/** Common intervals by name. An expression of somebody's own counts as "Custom". */
export function RepeatField({value, onChange}: CronProps): ReactElement {
    return (
        <Field label="Repeats">
            {links => (
                <Select
                    {...links}
                    value={EXAMPLES.includes(value) ? value : ""}
                    onChange={event => onChange(event.target.value)}
                >
                    <option value="" disabled>Custom</option>
                    {EXAMPLES.map(item => <option key={item} value={item}>{describeCron(item)}</option>)}
                </Select>
            )}
        </Field>
    );
}

export function CronField({value, onChange}: CronProps): ReactElement {
    return (
        <Field label="Cron expression" hint="Minute, hour, day of the month, month, and day of the week.">
            {links => (
                <Input
                    {...links}
                    code
                    maxLength={200}
                    value={value}
                    onChange={event => onChange(event.target.value)}
                />
            )}
        </Field>
    );
}
