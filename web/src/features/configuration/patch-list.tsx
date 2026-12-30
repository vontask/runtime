import type {ReactElement} from "react";

import {formatPath, formatValue, type Operation} from "./patch-path";

const VERBS: Readonly<Record<Operation["op"], string>> = {set: "Set", remove: "Remove", append: "Append"};

function describeGuard({expect, expectAbsent}: Operation): string | undefined {
    if (expectAbsent === true) {
        return "only if nothing is there";
    }

    return expect === undefined ? undefined : `only if it is ${formatValue(expect)}`;
}

/** Reads a semantic patch as sentences, in the order the operations apply. */
export function PatchList({operations}: {readonly operations: readonly Operation[]}): ReactElement {
    return (
        <ol className="rounded-sm bg-sunk px-3 py-1.5">
            {operations.map((operation, index) => {
                const guard: string | undefined = describeGuard(operation);

                return (
                    <li key={index} className="flex flex-wrap items-baseline gap-x-2 py-1 font-mono text-code">
                        <span className={`w-14 font-sans text-base ${operation.op === "remove" ? "text-fail" : "text-ink-mute"}`}>
                            {VERBS[operation.op]}
                        </span>
                        <span className="font-semibold break-all">{formatPath(operation.path)}</span>
                        {operation.op !== "remove" && (
                            <>
                                <span className="font-sans text-base text-ink-mute">{operation.op === "set" ? "to" : "with"}</span>
                                <span className="break-all">{formatValue(operation.value)}</span>
                            </>
                        )}
                        {guard !== undefined && <span className="font-sans text-note text-ink-mute">{guard}</span>}
                    </li>
                );
            })}
        </ol>
    );
}
