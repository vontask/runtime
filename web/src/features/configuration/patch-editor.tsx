import {useId} from "react";
import type {ReactElement} from "react";

import {Button} from "@/ui/button";
import {Input, Select} from "@/ui/field";

import {formatPath, formatValue, nameType, parsePath, parseValue, type Operation, type Segment} from "./patch-path";

type Guard = "none" | "expect" | "absent";

const GUARD_NOTES: Readonly<Record<Guard, string>> = {
    none: "Applies whatever the file holds at this path, even if somebody changes the inherited value later.",
    expect: "With any other value at this path, the application cannot be deployed until somebody corrects this.",
    absent: "With a value at this path, the application cannot be deployed until somebody corrects this.",
};

/** An operation as text, which may be incomplete while it is being typed. */
export interface Row {
    readonly key: number;
    readonly op: Operation["op"];
    readonly path: string;
    readonly value: string;
    readonly guard: Guard;
    readonly expected: string;
}

let sequence = 0;

function createRow(details: Partial<Row> = {}): Row {
    sequence += 1;

    return {key: sequence, op: "set", path: "", value: "", guard: "none", expected: "", ...details};
}

function readGuard({expect, expectAbsent}: Operation): Guard {
    if (expectAbsent === true) {
        return "absent";
    }

    return expect === undefined ? "none" : "expect";
}

export function readRows(operations: readonly Operation[]): readonly Row[] {
    if (operations.length === 0) {
        return [createRow()];
    }

    return operations.map(operation => createRow({
        op: operation.op,
        path: formatPath(operation.path),
        value: operation.value === undefined ? "" : formatValue(operation.value),
        guard: readGuard(operation),
        expected: operation.expect === undefined ? "" : formatValue(operation.expect),
    }));
}

function explainPath(text: string): string | undefined {
    try {
        parsePath(text);

        return undefined;
    } catch (exception) {
        return exception instanceof Error ? exception.message : "This path cannot be read.";
    }
}

interface Outcome {
    /** Undefined while any row cannot be read. */
    readonly operations: Operation[] | undefined;
}

export function writeRows(rows: readonly Row[]): Outcome {
    if (rows.length === 0 || rows.some(row => explainPath(row.path) !== undefined)) {
        return {operations: undefined};
    }

    return {
        operations: rows.map(({op, path, value, guard, expected}) => {
            const segments: Segment[] = parsePath(path);

            return {
                op,
                path: segments,
                ...(op === "remove" ? {} : {value: parseValue(value)}),
                ...(guard === "absent" ? {expectAbsent: true} : {}),
                ...(guard === "expect" ? {expect: parseValue(expected)} : {}),
            };
        }),
    };
}

interface EditorProps {
    readonly rows: readonly Row[];
    readonly onChange: (rows: readonly Row[]) => void;
}

export function PatchEditor({rows, onChange}: EditorProps): ReactElement {
    const id: string = useId();

    function update(key: number, details: Partial<Row>): void {
        onChange(rows.map(row => row.key === key ? {...row, ...details} : row));
    }

    return (
        <div>
            <p className="mb-3 max-w-2xl text-ink-soft">
                Each operation changes one value and leaves the rest of the inherited file as it is. Separate keys with
                dots. Pick a list item by its fields, such as{" "}
                <code className="font-mono text-code">servers[name=lobby].players</code>. Quote a key that contains a dot.
            </p>
            <ol className="grid gap-3">
                {rows.map((row, index) => {
                    const mistake: string | undefined = row.path === "" ? undefined : explainPath(row.path);

                    return (
                        <li key={row.key} className="border-l-2 border-here pl-3">
                            <div className="flex flex-wrap gap-2">
                                <Select
                                    aria-label={`Operation ${index + 1}`}
                                    className="w-28!"
                                    value={row.op}
                                    onChange={event => update(row.key, {op: event.target.value as Row["op"]})}
                                >
                                    <option value="set">Set</option>
                                    <option value="append">Append to</option>
                                    <option value="remove">Remove</option>
                                </Select>
                                <Input
                                    code
                                    aria-label={`Path ${index + 1}`}
                                    aria-invalid={mistake === undefined ? undefined : true}
                                    className="min-w-48 flex-1 basis-64"
                                    placeholder="settings.max-players"
                                    value={row.path}
                                    onChange={event => update(row.key, {path: event.target.value})}
                                />
                                <Button
                                    tone="quiet"
                                    icon="remove"
                                    aria-label={`Delete operation ${index + 1}`}
                                    disabled={rows.length === 1}
                                    className="h-9"
                                    onClick={() => onChange(rows.filter(candidate => candidate.key !== row.key))}
                                />
                            </div>
                            {mistake !== undefined && <p className="mt-1 text-note text-fail">{mistake}</p>}
                            <div className="mt-2 flex flex-wrap items-center gap-2">
                                {row.op !== "remove" && (
                                    <span className="relative min-w-48 flex-1 basis-64">
                                        <Input
                                            code
                                            aria-label={`Value ${index + 1}`}
                                            className="pr-28"
                                            placeholder="Value"
                                            value={row.value}
                                            onChange={event => update(row.key, {value: event.target.value})}
                                        />
                                        <span className="pointer-events-none absolute inset-y-0 right-2.5 flex items-center text-note text-ink-mute">
                                            {nameType(parseValue(row.value))}
                                        </span>
                                    </span>
                                )}
                                <Select
                                    aria-label={`Condition ${index + 1}`}
                                    aria-describedby={`${id}-${row.key}`}
                                    className="w-52!"
                                    value={row.guard}
                                    onChange={event => update(row.key, {guard: event.target.value as Guard})}
                                >
                                    <option value="none">Always</option>
                                    <option value="expect">Only if it currently is</option>
                                    <option value="absent">Only if nothing is there</option>
                                </Select>
                                {row.guard === "expect" && (
                                    <Input
                                        code
                                        aria-label={`Expected value ${index + 1}`}
                                        className="min-w-40 flex-1 basis-40"
                                        placeholder="Current value"
                                        value={row.expected}
                                        onChange={event => update(row.key, {expected: event.target.value})}
                                    />
                                )}
                            </div>
                            <p id={`${id}-${row.key}`} className="mt-1 max-w-2xl text-note text-ink-mute">
                                {GUARD_NOTES[row.guard]}
                            </p>
                        </li>
                    );
                })}
            </ol>
            <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1">
                <Button icon="add" onClick={() => onChange([...rows, createRow()])}>Add operation</Button>
                <p className="min-w-0 flex-1 basis-60 text-note text-ink-mute">
                    Changes another value in the same file. Operations apply from top to bottom.
                </p>
            </div>
        </div>
    );
}
