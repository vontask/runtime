import {useId, useState} from "react";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {canExempt, ExceptionDialog, type ExceptionSubject} from "@/features/governance/exception-dialog";
import {Button} from "@/ui/button";
import {Status} from "@/ui/status";

import {CONFIDENCE, describePlace, explainEvidence, type Finding} from "./finding-text";

interface ListProps {
    readonly findings: readonly Finding[];
    readonly file: Omit<ExceptionSubject, "key">;
    /** Undefined where there is nothing to decide, because the values stay protected anyway. */
    readonly onKeep?: (() => void) | undefined;
}

/** The credentials that were recognised in a file, and what somebody can do about each of them. */
export function FindingList({findings, file, onKeep}: ListProps): ReactElement {
    const {can} = useWorkspace();
    const [subject, setExceptionSubject] = useState<ExceptionSubject>();
    const note: string = useId();

    return (
        <>
            <ul className="border-t border-edge">
                {findings.map((finding, index) => {
                    const {kind, confidence, key = [], reference, line} = finding;
                    const place: string = describePlace(finding);
                    const exempted: ExceptionSubject = {...file, key};
                    // Without a key an exception would cover the whole file, which is more than one line of it.
                    const exact: boolean = key.length > 0 || line === undefined;

                    return (
                        <li
                            key={index}
                            className="grid gap-x-6 gap-y-1.5 border-b border-rule py-2.5
                                sm:grid-cols-[minmax(0,1fr)_auto] sm:items-start"
                        >
                            <div className="min-w-0">
                                <span className="flex flex-wrap items-baseline gap-x-4">
                                    <span className={key.length > 0 ? "font-mono text-code break-all" : "font-medium"}>
                                        {place}
                                    </span>
                                    <Status tone={CONFIDENCE[confidence].tone}>{CONFIDENCE[confidence].label}</Status>
                                </span>
                                <span className="block text-note text-ink-soft">
                                    {explainEvidence(kind)}
                                    {reference !== undefined && (
                                        <>
                                            {" "}The text shows{" "}
                                            <span className="font-mono break-words">{`\${${reference}}`}</span> instead.
                                        </>
                                    )}
                                </span>
                            </div>
                            <div className="flex flex-wrap gap-2">
                                <Button
                                    small
                                    disabled
                                    aria-label={`Adopt as secret: ${place}`}
                                    aria-describedby={note}
                                >
                                    Adopt as secret
                                </Button>
                                {exact && canExempt(exempted, can) && (
                                    <Button
                                        small
                                        aria-label={`Not a credential: ${place}`}
                                        onClick={() => setExceptionSubject(exempted)}
                                    >
                                        Not a credential
                                    </Button>
                                )}
                            </div>
                        </li>
                    );
                })}
            </ul>
            <div className="mt-3 flex flex-wrap items-start justify-between gap-x-6 gap-y-2">
                <p id={note} className="max-w-2xl text-note text-ink-mute">
                    A single value cannot be adopted here yet. Until then, store it as a secret and refer to it in the
                    configuration.
                </p>
                {onKeep !== undefined && (
                    <Button small icon="lock" onClick={onKeep}>Keep protected</Button>
                )}
            </div>
            {subject !== undefined && (
                <ExceptionDialog subject={subject} onClose={() => setExceptionSubject(undefined)} />
            )}
        </>
    );
}
