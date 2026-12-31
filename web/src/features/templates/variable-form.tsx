import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import {useWorkspace} from "@/app/workspace";
import {SecretField} from "@/features/secrets/secret-field";
import {CreateDialog} from "@/features/secrets/secrets-page";
import {Button} from "@/ui/button";
import {Field, Input, Select, Textarea} from "@/ui/field";

import {
    describeRules,
    nameVariable,
    needsValue,
    readDraft,
    type ValueDraft,
    type ValueDrafts,
    type Variable,
} from "./variable-values";

interface FormProps {
    readonly variables: readonly Variable[];
    readonly drafts: ValueDrafts;
    readonly problems: Readonly<Record<string, string>>;
    /** Where the values will be set, which decides the secrets that can be used. */
    readonly node: ScopeNode | undefined;
    readonly environmentId?: string | undefined;
    readonly onChange: (drafts: ValueDrafts) => void;
}

/** Asks for the values of a template's variables. What has to be filled in comes first. */
export function VariableForm({variables, drafts, problems, node, environmentId, onChange}: FormProps): ReactElement {
    const groups: readonly (readonly [string, readonly Variable[]])[] = [
        ["Values that it needs", variables.filter(needsValue)],
        ["Values that you can leave as they are", variables.filter(variable => !needsValue(variable))],
    ];

    return (
        <div className="grid gap-7">
            {groups.map(([title, members]) => members.length > 0 && (
                <section key={title} aria-label={title}>
                    <h3 className="mb-3 font-semibold">{title}</h3>
                    <div className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
                        {members.map(variable => (
                            <VariableField
                                key={variable.name}
                                variable={variable}
                                draft={readDraft(drafts, variable.name)}
                                problem={problems[variable.name]}
                                node={node}
                                environmentId={environmentId}
                                onChange={draft => onChange({...drafts, [variable.name]: draft})}
                            />
                        ))}
                    </div>
                </section>
            ))}
        </div>
    );
}

interface FieldProps {
    readonly variable: Variable;
    readonly draft: ValueDraft;
    readonly problem: string | undefined;
    readonly node: ScopeNode | undefined;
    readonly environmentId: string | undefined;
    readonly onChange: (draft: ValueDraft) => void;
}

function VariableField({variable, draft, problem, node, environmentId, onChange}: FieldProps): ReactElement {
    const {type, choices = [], default: fallback = "", description = ""} = variable;
    const label: string = nameVariable(variable);

    function changeText(text: string): void {
        onChange({...draft, text});
    }

    // A list already shows what it accepts.
    const rules: string = type === "choice" || type === "boolean" ? "" : describeRules(variable);
    const notes: readonly string[] = [description, rules].filter(note => note !== "");

    const hint: ReactNode = notes.length === 0
        ? undefined
        : notes.map(note => <span key={note} className="block break-words">{note}</span>);

    if (type === "secret") {
        return (
            <SecretInput
                label={label}
                description={description}
                optional={!needsValue(variable)}
                node={node}
                environmentId={environmentId}
                value={draft.secretId}
                onChange={secretId => onChange({...draft, secretId})}
            />
        );
    }

    if (type === "choice" || type === "boolean") {
        return (
            <Field label={label} hint={hint} error={problem}>
                {links => (
                    <Select {...links} value={draft.text} onChange={event => changeText(event.target.value)}>
                        <option value="" disabled={needsValue(variable)}>
                            {describeVacancy(variable)}
                        </option>
                        {(type === "boolean" ? ["true", "false"] : choices).map(choice => (
                            <option key={choice} value={choice}>{choice}</option>
                        ))}
                    </Select>
                )}
            </Field>
        );
    }

    return (
        <Field label={label} hint={hint} error={problem}>
            {links => fallback.includes("\n")
                ? (
                    <Textarea
                        {...links}
                        code
                        rows={4}
                        placeholder={fallback}
                        value={draft.text}
                        onChange={event => changeText(event.target.value)}
                    />
                )
                : (
                    <Input
                        {...links}
                        inputMode={type === "integer" ? "numeric" : type === "number" ? "decimal" : "text"}
                        placeholder={fallback}
                        value={draft.text}
                        onChange={event => changeText(event.target.value)}
                    />
                )}
        </Field>
    );
}

/** What a list offers in place of a value. */
function describeVacancy(variable: Variable): string {
    const {default: fallback = ""} = variable;

    if (needsValue(variable)) {
        return "Choose a value";
    }

    return fallback === "" ? "Leave it empty" : `${fallback} (default)`;
}

interface SecretProps {
    readonly label: string;
    readonly description: string;
    readonly optional: boolean;
    readonly node: ScopeNode | undefined;
    readonly environmentId: string | undefined;
    readonly value: string;
    readonly onChange: (secretId: string) => void;
}

function SecretInput(props: SecretProps): ReactElement {
    const {label, description, optional, node, environmentId, value, onChange} = props;
    const {can} = useWorkspace();
    const [creating, setCreatorOpen] = useState(false);
    const scopeId: string | undefined = node?.scope.id;

    return (
        <div className="grid content-start gap-2">
            <SecretField
                label={label}
                hint={(
                    <>
                        {description !== "" && <span className="block break-words">{description}</span>}
                        <span className="block">
                            A stored secret on {node === undefined ? "this place" : describeNode(node)} or above it. Its
                            value never appears in the configuration.
                        </span>
                    </>
                )}
                optional={optional}
                node={node}
                environmentId={environmentId}
                value={value}
                onChange={onChange}
            />
            {scopeId !== undefined && can("secret.write", {scopeId}) && (
                <Button small icon="add" className="justify-self-start" onClick={() => setCreatorOpen(true)}>
                    New secret
                </Button>
            )}
            {creating && scopeId !== undefined && (
                <CreateDialog
                    place={{scopeId, environmentId}}
                    onDone={secret => onChange(secret.id)}
                    onClose={() => setCreatorOpen(false)}
                />
            )}
        </div>
    );
}

function describeNode({scope}: ScopeNode): string {
    return scope.kind === "root" ? "the workspace" : scope.name;
}
