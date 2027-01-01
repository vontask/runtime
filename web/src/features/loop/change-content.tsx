import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {formatBytes} from "@/features/configuration/layers";
import type {Operation} from "@/features/configuration/patch-path";
import {CodeView} from "@/ui/code";
import {Choice} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Callout, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

import {explainKeys, readOperations, writeValue, type KeyChange, type KeyEffect, type KeyValue} from "./change-keys";
import type {LiveChange} from "./loop-text";

interface ContentProps {
    readonly change: LiveChange;
    /** What the change does, with the released values where they are known. */
    readonly operations: readonly Operation[];
    /** What the application holds of its own for this file at the destination. */
    readonly own: Schema<"Entry"> | undefined;
    /** False while the released values or the application’s own ones are still being read. */
    readonly settled: boolean;
}

type ContentView = "keys" | "source";

export function ChangeContent({change, operations, own, settled}: ContentProps): ReactElement {
    const {path, form, size, detail} = change;
    const [chosen, setContentView] = useState<ContentView>("keys");

    if (detail === undefined && form === "withheld") {
        return (
            <Section title="What changed">
                <p className="max-w-2xl text-ink-soft">{describeAbsence(change)}</p>
            </Section>
        );
    }

    if (detail === undefined) {
        return (
            <Section title="What changed">
                <p className="max-w-2xl text-ink-soft">
                    You can see that this file changed, but not its content. Reading files needs its own permission for
                    this application and environment, which a workspace administrator can grant.
                </p>
            </Section>
        );
    }

    const {before, after} = detail;
    const structured: boolean = operations.length > 0;
    const view: ContentView = structured ? chosen : "source";

    if (form === "missing" || form === "withheld" || (form === "asset" && after === undefined)) {
        return (
            <Section title={form === "missing" ? "What is missing" : "What changed"}>
                <p className="mb-3 max-w-2xl text-ink-soft">{describeAbsence(change)}</p>
                {before !== undefined && <CodeView label={`Published content of ${path}`} path={path} value={before} />}
            </Section>
        );
    }

    const running: string = size === undefined ? "" : ` The running file has ${formatBytes(size)}.`;

    return (
        <Section
            title="What changed"
            note={view === "keys"
                ? "Compared with the release that the instance runs."
                : `The source text, where references such as \${name} stay as they are.${running}`}
            actions={structured && (
                <Choice
                    label="How to show the change"
                    value={view}
                    options={[{value: "keys", label: "Changed keys"}, {value: "source", label: "Source text"}]}
                    onChange={setContentView}
                />
            )}
        >
            {view === "keys" && (settled
                ? <KeyTable operations={operations} own={own} />
                : <Pending rows={operations.length} />)}
            {view === "source" && (after === undefined
                ? (
                    <Callout>
                        The new source cannot be shown, because the change does not combine with the present
                        configuration.
                    </Callout>
                )
                : <CodeView label={`Changes to ${path}`} path={path} value={after} original={before ?? ""} />)}
        </Section>
    );
}

function describeAbsence({form, withheld = []}: LiveChange): string {
    if (form === "missing") {
        return "The release contains this file, but it is gone from the machine. You can put it back, or leave it "
            + "missing on this instance. To remove it from the application, edit the configuration.";
    }

    if (form === "asset") {
        return "The file is a binary, so its content is not compared here. It can be published once its upload to "
            + "asset storage has been verified.";
    }

    return `The content stayed on the machine${withheld.length === 0 ? "" : " for the reasons above"}, so there is `
        + "nothing to compare.";
}

const EFFECTS: Readonly<Record<KeyEffect, {readonly label: string; readonly detail: string}>> = {
    sets: {label: "Sets a value", detail: "The application gets a value of its own."},
    appends: {label: "Adds to the list", detail: "The rest of the list stays inherited."},
    removes: {label: "Removes the key", detail: "The application drops a key that it would inherit."},
    inherits: {label: "Restores inheritance", detail: "The application’s own setting goes away."},
};

interface TableProps {
    readonly operations: readonly Operation[];
    readonly own: Schema<"Entry"> | undefined;
}

function KeyTable({operations, own}: TableProps): ReactElement {
    const settings: readonly Operation[] = readOperations(own?.patch);
    const keys: readonly KeyChange[] = explainKeys(operations, settings);

    // An own file replaces everything below it, so none of its keys inherits.
    const detached: boolean = own?.kind === "file";

    return (
        <>
            {detached && (
                <div className="mb-3">
                    <Callout>
                        The application has its own copy of this file here, so the change edits that copy and nothing is
                        inherited.
                    </Callout>
                </div>
            )}
            <Ledger
                label="Changed keys"
                columns={["Key", ...(detached ? [] : ["Inherited"]), "Released", "On the machine", "What it does"]}
            >
                {keys.map((key, index) => (
                    <tr key={index}>
                        <Cell><KeyName name={key.path} /></Cell>
                        {!detached && <Cell label="Inherited"><ValueMark value={key.inherited} /></Cell>}
                        <Cell label="Released"><ValueMark value={key.former} /></Cell>
                        <Cell label="On the machine"><ValueMark value={key.current} strong /></Cell>
                        <Cell label="What it does"><EffectMark effect={key.effect} detached={detached} /></Cell>
                    </tr>
                ))}
            </Ledger>
        </>
    );
}

/** A change of the document itself has no key. */
export function KeyName({name}: {readonly name: string}): ReactElement {
    return name === ""
        ? <span className="font-medium">The whole file</span>
        : <span className="font-mono text-code font-semibold break-all">{name}</span>;
}

interface MarkProps {
    readonly value: KeyValue;
    readonly strong?: boolean;
}

/** Shows a value in full, unless it is so long that it would push the other columns away. */
export function ValueMark({value, strong = false}: MarkProps): ReactElement {
    if (value.kind !== "value") {
        return <span className="text-ink-mute">{writeValue(value)}</span>;
    }

    return (
        <span className={`line-clamp-6 max-w-sm font-mono text-code break-all ${strong ? "text-ink" : "text-ink-soft"}`}>
            {writeValue(value)}
        </span>
    );
}

interface EffectProps {
    readonly effect: KeyEffect;
    readonly detached: boolean;
}

function EffectMark({effect, detached}: EffectProps): ReactElement {
    const {label, detail} = EFFECTS[effect];

    return (
        <>
            <span className="font-medium">{label}</span>
            {!detached && <span className="block text-note text-ink-mute">{detail}</span>}
        </>
    );
}
