import type {ReactElement} from "react";

import {formatBytes} from "@/features/configuration/layers";
import {WorkloadSummary} from "@/features/configuration/workload-summary";
import {CodeView} from "@/ui/code";
import {Cell, Ledger} from "@/ui/ledger";
import {Section} from "@/ui/page";

import type {Definition} from "./template-definition";
import {describeRules, needsValue, type Variable} from "./variable-values";

/** Everything that a version of a template contains. All of it is somebody's input and appears only as text. */
export function DefinitionView({definition}: {readonly definition: Definition}): ReactElement {
    const {workload = {}, files = [], variables = [], protected: guarded = []} = definition;

    return (
        <>
            {guarded.length > 0 && (
                <Section
                    title="Protected paths"
                    note={"Delegated users cannot read or change these paths while an application pins this "
                        + "version. Settings and volumes are protected as well."}
                >
                    <ul className="border-t border-edge">
                        {guarded.map((pattern, index) => (
                            <li
                                key={`${pattern.volume ?? ""}:${pattern.path}:${index}`}
                                className="border-b border-rule py-2"
                            >
                                <span className="font-mono text-code font-semibold break-all">
                                    {pattern.volume === undefined || pattern.volume === ""
                                        ? "Server files"
                                        : pattern.volume === "*"
                                            ? "Every place"
                                            : `Volume ${pattern.volume}`}
                                    :{pattern.path === "" ? "/ (whole place)" : `/${pattern.path}`}
                                </span>
                            </li>
                        ))}
                    </ul>
                </Section>
            )}
            <Section
                title="Variables"
                note="Each application can choose its own values. The rules are checked before anything is published."
            >
                {variables.length === 0
                    ? <p className="py-2 text-ink-mute">This version has no variables.</p>
                    : <VariableTable variables={variables} />}
            </Section>
            <Section
                title="Container and resources"
                note="Every application starts from this and can replace any part of it."
            >
                <div className="mt-2"><WorkloadSummary workload={workload} /></div>
            </Section>
            {files.length > 0 && (
                <Section title="Files" note="Written into the directory of every application that uses this version.">
                    <ul className="border-t border-edge">
                        {files.map(file => <FileRow key={file.path} file={file} />)}
                    </ul>
                </Section>
            )}
        </>
    );
}

const TYPES: Readonly<Record<Variable["type"], string>> = {
    text: "Text",
    integer: "Whole number",
    number: "Number",
    boolean: "True or false",
    choice: "Choice",
    secret: "Secret",
};

function VariableTable({variables}: {readonly variables: readonly Variable[]}): ReactElement {
    return (
        <Ledger label="Variables" columns={["Name", "Type", "Default", "Rules"]}>
            {variables.map(variable => {
                const {name, title = "", description = "", type, default: fallback = ""} = variable;
                const rules: string = type === "secret" || type === "boolean" ? "" : describeRules(variable);

                return (
                    <tr key={name}>
                        <Cell>
                            <span className="font-mono text-code font-semibold break-all">{name}</span>
                            {title !== "" && <span className="block break-words">{title}</span>}
                            {description !== "" && (
                                <span className="block max-w-md text-note break-words text-ink-mute">{description}</span>
                            )}
                        </Cell>
                        <Cell label="Type">{TYPES[type]}</Cell>
                        <Cell label="Default">
                            {fallback === ""
                                ? (
                                    <span className="text-ink-mute">
                                        {needsValue(variable) ? "None, so it needs a value" : "None"}
                                    </span>
                                )
                                : <code className="font-mono text-code break-all">{fallback}</code>}
                        </Cell>
                        <Cell label="Rules">
                            <span className={`block max-w-xs break-words ${rules === "" ? "text-ink-mute" : ""}`}>
                                {rules === "" ? "None" : rules}
                            </span>
                        </Cell>
                    </tr>
                );
            })}
        </Ledger>
    );
}

function FileRow({file}: {readonly file: NonNullable<Definition["files"]>[number]}): ReactElement {
    const {path, text, base64 = "", executable = false, template = false} = file;
    const size: number = text === undefined ? Math.floor(base64.length * 3 / 4) : new TextEncoder().encode(text).length;

    const traits: readonly string[] = [
        formatBytes(size),
        ...(template ? ["variables are filled in"] : []),
        ...(executable ? ["executable"] : []),
    ];

    const heading: ReactElement = (
        <>
            <span className="font-mono text-code font-semibold break-all">{path}</span>
            <span className="ml-3 text-note text-ink-mute">{traits.join(", ")}</span>
        </>
    );

    return (
        <li className="border-b border-rule py-2">
            {text === undefined
                ? heading
                : (
                    <details>
                        <summary>{heading}</summary>
                        <div className="mt-2"><CodeView label={`Content of ${path}`} path={path} value={text} /></div>
                    </details>
                )}
        </li>
    );
}
