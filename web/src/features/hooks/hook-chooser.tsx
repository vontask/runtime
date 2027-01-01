import type {ReactElement} from "react";

import {Field, Input, Select} from "@/ui/field";

import type {HookChoice} from "./hook-text";

interface ChooserProps {
    readonly choice: HookChoice;
    readonly onChange: (choice: HookChoice) => void;
}

export function HookChooser({choice, onChange}: ChooserProps): ReactElement {
    return (
        <>
            <Field label="Hooks to run">
                {links => (
                    <Select
                        {...links}
                        value={choice.select}
                        onChange={event => onChange({...choice, select: event.target.value as HookChoice["select"]})}
                    >
                        <option value="pending">Pending hooks</option>
                        <option value="matched">Hooks that matched the most recent changes</option>
                        <option value="named">Hooks by name</option>
                    </Select>
                )}
            </Field>
            {choice.select === "named" && (
                <Field label="Hook names" hint="Separate several names with commas or spaces.">
                    {links => (
                        <Input
                            {...links}
                            code
                            value={choice.names}
                            onChange={event => onChange({...choice, names: event.target.value})}
                        />
                    )}
                </Field>
            )}
        </>
    );
}
