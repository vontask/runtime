import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {diffQuery, moveDiffQuery, type DiffRequest} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {VariableValue} from "@/features/configuration/item-pane";
import {CodeView} from "@/ui/code";
import {Icon} from "@/ui/icon";
import {Callout, Failure, Pending} from "@/ui/notice";

function describeImpact(item: Schema<"PreviewItem">): string {
    const {addedFiles, changedFiles, removedFiles, changedVariables, workloadChanged} = item;

    const parts: readonly string[] = [
        ...(addedFiles > 0 ? [`${addedFiles} added`] : []),
        ...(changedFiles > 0 ? [`${changedFiles} changed`] : []),
        ...(removedFiles > 0 ? [`${removedFiles} removed`] : []),
        ...(changedVariables > 0 ? [changedVariables === 1 ? "1 variable" : `${changedVariables} variables`] : []),
        ...(workloadChanged ? ["container and resources"] : []),
    ];

    return parts.length === 0 ? "No difference in the result" : parts.join(", ");
}

/** What a comparison is about: a draft that is not published, or a move that has not happened. */
export type ImpactSource =
    | {readonly kind: "draft"; readonly draftId: string}
    | {readonly kind: "move"; readonly scopeId: string; readonly parentId: string};

interface ListProps {
    readonly source: ImpactSource;
    readonly items: readonly Schema<"PreviewItem">[];
}

/** Shows what each application would receive, with the differences in its text. */
export function ImpactList({source, items}: ListProps): ReactElement {
    const {findScope, findEnvironment} = useWorkspace();
    const [chosen, setChosenKey] = useState<string>();

    if (items.length === 0) {
        return <p className="py-2 text-ink-mute">No application would change.</p>;
    }

    // The first difference is open from the start, because reviewing it is the reason to be here.
    const current: string = chosen ?? `${items[0]?.applicationId}/${items[0]?.environmentId}`;

    return (
        <ol className="border-t border-edge">
            {items.map(item => {
                const {applicationId, environmentId, applicationPath} = item;
                const key = `${applicationId}/${environmentId}`;
                const open: boolean = key === current;

                return (
                    <li key={key} className="border-b border-rule">
                        <button
                            type="button"
                            aria-expanded={open}
                            onClick={() => setChosenKey(open ? "" : key)}
                            className="flex min-h-11 w-full flex-wrap items-center gap-x-3 py-1.5 text-left -outline-offset-2 hover:bg-sunk"
                        >
                            <Icon name={open ? "down" : "right"} className="text-ink-mute" />
                            <span className="font-medium">{findScope(applicationId)?.scope.name ?? applicationPath}</span>
                            <span className="text-ink-mute">{findEnvironment(environmentId)?.name}</span>
                            <span className="ml-auto text-ink-soft max-sm:basis-full max-sm:pl-7">{describeImpact(item)}</span>
                        </button>
                        {open && <Difference source={source} request={{applicationId, environmentId}} />}
                    </li>
                );
            })}
        </ol>
    );
}

interface DifferenceProps {
    readonly source: ImpactSource;
    readonly request: DiffRequest;
}

const STATUS_MARKS: Readonly<Record<Schema<"DiffStatus">, readonly [string, string]>> = {
    added: ["Added", "text-gain"],
    changed: ["Changed", "text-ink-soft"],
    removed: ["Removed", "text-fail"],
};

interface EntryProps {
    readonly name: string;
    readonly status: Schema<"DiffStatus">;
    readonly children: ReactNode;
}

function DifferenceEntry({name, status, children}: EntryProps): ReactElement {
    const [label, colour] = STATUS_MARKS[status];

    return (
        <div>
            <h3 className="mb-1.5 flex items-baseline gap-3">
                <span className="font-medium break-all">{name}</span>
                <span className={`text-note ${colour}`}>{label}</span>
            </h3>
            {children}
        </div>
    );
}

function Difference({source, request}: DifferenceProps): ReactElement {
    const {id} = useWorkspace();

    const drafted = useQuery({
        ...diffQuery(id, source.kind === "draft" ? source.draftId : "", request),
        enabled: source.kind === "draft",
    });

    const moved = useQuery({
        ...moveDiffQuery(id, source.kind === "move" ? source : {scopeId: "", parentId: ""}, request),
        enabled: source.kind === "move",
    });

    const {data, error, refetch} = source.kind === "draft" ? drafted : moved;

    if (error !== null) {
        return <Failure error={error} subject="this comparison" retry={refetch} />;
    }

    if (data === undefined) {
        return <div className="pb-4 pl-7"><Pending rows={3} /></div>;
    }

    const {files, variables, workloadChanged, beforeWorkload, afterWorkload, violations} = data;

    return (
        <div className="grid gap-5 pt-1 pb-6 sm:pl-7">
            {violations.map(({code, message}) => (
                <Callout key={`${code}/${message}`} tone="warning">{message}</Callout>
            ))}
            {files.map(file => (
                <DifferenceEntry key={file.path} name={file.path} status={file.status}>
                    {file.binary || file.truncated
                        ? (
                            <p className="text-ink-soft">
                                {file.binary ? "Binary content cannot be compared here." : "Too large to compare here."}
                            </p>
                        )
                        : (
                            <CodeView
                                label={`Changes to ${file.path}`}
                                path={file.path}
                                value={file.afterText ?? ""}
                                original={file.beforeText ?? ""}
                            />
                        )}
                </DifferenceEntry>
            ))}
            {variables.map(({name, status, before, after, conversion}) => (
                <DifferenceEntry key={name} name={name} status={status}>
                    <div className="grid gap-1.5">
                        {before !== undefined && <div className="opacity-70"><span className="sr-only">Before: </span><VariableValue source={before} /></div>}
                        {before !== undefined && after !== undefined && <span className="text-note text-ink-mute">becomes</span>}
                        {after !== undefined && <VariableValue source={after} conversion={conversion} />}
                    </div>
                </DifferenceEntry>
            ))}
            {workloadChanged && (
                <DifferenceEntry name="Container and resources" status="changed">
                    <CodeView
                        label="Changes to the container and resources"
                        path="workload.json"
                        value={JSON.stringify(afterWorkload ?? {}, null, 2)}
                        original={JSON.stringify(beforeWorkload ?? {}, null, 2)}
                    />
                </DifferenceEntry>
            )}
        </div>
    );
}
