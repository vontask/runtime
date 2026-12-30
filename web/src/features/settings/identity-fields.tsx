import type {ReactElement} from "react";

import {Field, Input} from "@/ui/field";

interface FieldsProps {
    readonly name: string;
    readonly slug: string;
    readonly hint?: string;
    readonly onName: (name: string) => void;
    readonly onSlug: (slug: string) => void;
}

/** The display name and the slug that appears in addresses. */
export function IdentityFields({name, slug, hint, onName, onSlug}: FieldsProps): ReactElement {
    return (
        <>
            <Field label="Name">
                {links => (
                    <Input
                        {...links}
                        autoFocus
                        maxLength={100}
                        value={name}
                        onChange={event => onName(event.target.value)}
                    />
                )}
            </Field>
            <Field label="Slug" hint={hint ?? "Used in addresses. Lowercase letters, digits, and hyphens."}>
                {links => (
                    <Input
                        {...links}
                        code
                        maxLength={63}
                        value={slug}
                        onChange={event => onSlug(event.target.value.toLowerCase())}
                    />
                )}
            </Field>
        </>
    );
}
