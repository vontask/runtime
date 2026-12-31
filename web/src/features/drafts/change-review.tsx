import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {entryQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ContentView, PayloadView} from "@/features/configuration/item-pane";
import {comparePatches, type PatchStep} from "@/features/configuration/patch-diff";
import {formatValue, type Operation} from "@/features/configuration/patch-path";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Icon} from "@/ui/icon";
import {Failure, Pending} from "@/ui/notice";

import {describeKind, KIND_ICONS} from "./change-text";

type Change = Schema<"Change">;
type Entry = Schema<"Entry">;

interface ReviewProps {
    readonly draftId: string;
    readonly changes: readonly Change[];
}

/** The changes as they were written, each beside what is published now. */
export function ChangeReview({draftId, changes}: ReviewProps): ReactElement {
    const {findEnvironment} = useWorkspace();
    const [chosen, setChosenId] = useState<string>();

    return (
        <ol className="border-t border-edge">
            {changes.map((change, index) => {
                const {id, kind, path, scopeId, environmentId} = change;
                const open: boolean = chosen === undefined ? index === 0 : chosen === id;

                return (
                    <li key={id} className="border-b border-rule">
                        <div className="flex min-h-11 flex-wrap items-center gap-x-3 py-1.5 hover:bg-sunk">
                            <button
                                type="button"
                                aria-expanded={open}
                                onClick={() => setChosenId(open ? "" : id)}
                                className="flex min-w-0 items-center gap-3 text-left -outline-offset-2 pointer-coarse:min-h-10"
                            >
                                <Icon name={open ? "down" : "right"} className="text-ink-mute" />
                                <Icon name={KIND_ICONS[kind]} className="text-ink-mute" />
                                <span className={`min-w-0 font-mono text-code font-semibold break-all ${change.delete ? "line-through" : ""}`}>
                                    {kind === "workload" ? "How it runs" : path}
                                </span>
                                <span className="shrink-0 text-ink-soft">{describeKind(change)}</span>
                            </button>
                            <span className="ml-auto max-sm:basis-full max-sm:pl-14">
                                <ScopeLink scopeId={scopeId} environmentId={environmentId} />
                                <span className="text-ink-mute">
                                    , {findEnvironment(environmentId)?.name ?? "all environments"}
                                </span>
                            </span>
                        </div>
                        {open && <div className="pt-1 pb-5 sm:pl-14"><Comparison draftId={draftId} change={change} /></div>}
                    </li>
                );
            })}
        </ol>
    );
}

interface ComparisonProps {
    readonly draftId: string;
    readonly change: Change;
}

function Comparison({draftId, change}: ComparisonProps): ReactElement {
    const {id} = useWorkspace();
    const {entryId} = change;
    const {data, error, refetch} = useQuery({...entryQuery(id, entryId ?? ""), enabled: entryId !== undefined});

    if (error !== null) {
        return <Failure error={error} subject="what is published now" retry={refetch} />;
    }

    if (entryId !== undefined && data === undefined) {
        return <Pending rows={2} />;
    }

    if (change.delete) {
        return (
            <div className="grid gap-1.5">
                <p className="text-ink-soft">Removes this from the scope. It held:</p>
                {data !== undefined && <EntryContent entry={data} />}
            </div>
        );
    }

    return (
        <div className="grid gap-3">
            <ReachChanges before={data} after={change} />
            {change.patch !== undefined && data?.patch !== undefined
                ? <PatchChanges steps={comparePatches(data.patch.operations, change.patch.operations)} />
                : <Written draftId={draftId} change={change} before={data} />}
        </div>
    );
}

function EntryContent({entry}: {readonly entry: Entry}): ReactElement | null {
    return entry.kind === "file"
        ? <ContentView path={entry.path} source={{kind: "entry", entryId: entry.id}} />
        : <PayloadView payload={entry} />;
}

interface WrittenProps extends ComparisonProps {
    readonly before: Entry | undefined;
}

function Written({draftId, change, before}: WrittenProps): ReactElement {
    const {id, kind, path} = change;

    if (kind === "exclusion") {
        return <p className="text-ink-soft">Leaves out a file that would otherwise be inherited.</p>;
    }

    if (kind === "file") {
        return <ContentView path={path} source={{kind: "change", draftId, changeId: id}} />;
    }

    return (
        <div className="grid gap-1.5">
            {before !== undefined && (
                <>
                    <div className="opacity-70"><span className="sr-only">Before: </span><PayloadView payload={before} /></div>
                    <span className="text-note text-ink-mute">becomes</span>
                </>
            )}
            <PayloadView payload={change} />
        </div>
    );
}

type Reach = Pick<Change, "mandatory" | "include" | "exclude">;

interface ReachProps {
    readonly before: Reach | undefined;
    readonly after: Reach;
}

/** Changes to who receives an entry matter as much as its content, and would otherwise go unnoticed. */
function ReachChanges({before, after}: ReachProps): ReactElement | null {
    const {findScope} = useWorkspace();

    function describeScopes({include, exclude}: Reach): string {
        const chosen: readonly string[] = include.length > 0 ? include : exclude;
        const names: string = chosen.map(id => findScope(id)?.scope.name ?? "a hidden scope").join(", ");

        if (names === "") {
            return "Everything below";
        }

        return include.length > 0 ? `Only ${names}` : `All except ${names}`;
    }

    const earlier: string | undefined = before === undefined ? undefined : describeScopes(before);
    const later: string = describeScopes(after);

    const lines: readonly string[] = [
        ...(earlier === later || (earlier === undefined && later === "Everything below")
            ? []
            : [earlier === undefined ? `Applies to: ${later}` : `Applies to: ${earlier}, becomes ${later}`]),
        ...(after.mandatory === (before?.mandatory ?? false)
            ? []
            : [after.mandatory ? "Becomes mandatory for everything below" : "Is no longer mandatory"]),
    ];

    if (lines.length === 0) {
        return null;
    }

    return <ul className="font-medium">{lines.map(line => <li key={line}>{line}</li>)}</ul>;
}

function describeOperation({op, value}: Operation): string {
    if (op === "remove") {
        return "removed";
    }

    return op === "append" ? `append ${formatValue(value)}` : formatValue(value);
}

/** Reads the difference between two patches by setting, so a reviewer does not have to compare two lists. */
function PatchChanges({steps}: {readonly steps: readonly PatchStep[]}): ReactElement {
    if (steps.length === 0) {
        return <p className="text-ink-soft">The patch sets the same values as before.</p>;
    }

    return (
        <ul aria-label="Settings that change" className="rounded-sm bg-sunk px-3 py-1.5">
            {steps.map(({key, path, before, after}) => (
                <li key={key} className="flex flex-wrap items-baseline gap-x-2 py-1 font-mono text-code">
                    <span className="font-semibold break-all">{path}</span>
                    {before !== undefined && (
                        <span className="break-all text-ink-mute line-through">
                            <span className="sr-only">Before: </span>{describeOperation(before)}
                        </span>
                    )}
                    {after === undefined
                        ? <span className="font-sans text-base text-ink-soft">no longer patched here</span>
                        : <span className="break-all">{describeOperation(after)}</span>}
                </li>
            ))}
        </ul>
    );
}
