import {useQuery} from "@tanstack/react-query";
import type {ReactElement, ReactNode} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {secretsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Field, Select} from "@/ui/field";

interface FieldProps {
    readonly label: string;
    readonly hint: ReactNode;
    /** Where the variable is set that refers to the secret. */
    readonly node: ScopeNode | undefined;
    readonly environmentId: string | undefined;
    readonly value: string;
    /** Offers to choose nothing. */
    readonly optional?: boolean;
    readonly onChange: (secretId: string) => void;
}

/** Offers the secrets that reach every place the variable does, which is the rule that the server applies. */
export function SecretField(props: FieldProps): ReactElement {
    const {label, hint, node, environmentId, value, optional = false, onChange} = props;
    const {id, holds, findScope, can} = useWorkspace();
    const secrets = useQuery({...secretsQuery(id), enabled: holds("secret.read")});
    const lineage: ReadonlySet<string> = new Set(traceLineage(node).map(({scope}) => scope.id));

    const usable: readonly Schema<"Secret">[] = (secrets.data ?? []).filter(secret => lineage.has(secret.scopeId)
        && can("secret.use", secret)
        && (secret.environmentId === undefined || secret.environmentId === environmentId));

    const vacant: boolean = usable.length === 0 && !secrets.isLoading;

    return (
        <Field label={label} hint={hint}>
            {links => (
                <Select {...links} value={value} onChange={event => onChange(event.target.value)}>
                    <option value="" disabled={!optional}>
                        {vacant ? "No usable secrets" : optional ? "None" : "Choose a secret"}
                    </option>
                    {usable.map(secret => (
                        <option key={secret.id} value={secret.id}>
                            {secret.name} ({findScope(secret.scopeId)?.scope.name})
                        </option>
                    ))}
                </Select>
            )}
        </Field>
    );
}
