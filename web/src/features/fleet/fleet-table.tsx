import {useQuery} from "@tanstack/react-query";
import {useMemo} from "react";
import type {ReactElement, ReactNode} from "react";

import {listApplications, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {instancesQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {Icon} from "@/ui/icon";
import {Cell, Ledger} from "@/ui/ledger";
import {Glyph, type StatusTone} from "@/ui/status";

import {assessInstance, pickWorst} from "./condition";

type Target = Schema<"Target">;
type Instance = Schema<"Instance">;

/** Reduces an instance to the word that explains why it is not simply ready. */
function classifyInstance(instance: Instance): string | undefined {
    const {tone} = assessInstance(instance);
    const {state, drifted} = instance.observed;

    if (tone === "settled") {
        return undefined;
    }

    if (tone === "moving") {
        return "updating";
    }

    if (tone === "idle") {
        return "stopped";
    }

    if ((instance.holds?.length ?? 0) > 0) {
        return "held";
    }

    switch (state) {
        case "failed":
        case "damaged":
            return "failed";
        case "unknown":
            return "not reporting";
        case "pending":
            return "unplaced";
        default:
            return drifted.length > 0 ? "edited" : "not ready";
    }
}

const NOTE_COLOURS: Readonly<Partial<Record<StatusTone, string>>> = {
    warning: "text-warn",
    unknown: "text-warn",
    failed: "text-fail",
};

interface TallyProps {
    readonly targets: readonly Target[];
    /** The instances of those targets. */
    readonly instances: readonly Instance[];
}

export function TallyMark({targets, instances}: TallyProps): ReactElement {
    if (targets.length === 0) {
        return <span className="text-ink-mute"><span aria-hidden="true">–</span><span className="sr-only">Not set up</span></span>;
    }

    const wanted: number = targets.reduce((total, {replicas}) => total + replicas, 0);
    const ready: number = targets.reduce((total, {status}) => total + status.ready, 0);
    const notes = new Map<string, {readonly tone: StatusTone; readonly count: number}>();

    let worst: StatusTone | undefined;

    for (const instance of instances) {
        const {tone} = assessInstance(instance);
        const word: string | undefined = classifyInstance(instance);

        worst = pickWorst(worst, tone);

        if (word !== undefined) {
            notes.set(word, {tone, count: (notes.get(word)?.count ?? 0) + 1});
        }
    }

    return (
        <span className="inline-flex flex-wrap items-center gap-x-2">
            <Glyph tone={worst ?? (wanted === 0 ? "idle" : "waiting")} />
            <span>{wanted === 0 ? "Scaled to zero" : `${ready} of ${wanted} ready`}</span>
            {[...notes].map(([word, {tone, count}]) => (
                <span key={word} className={`text-note ${NOTE_COLOURS[tone] ?? "text-ink-mute"}`}>{count} {word}</span>
            ))}
        </span>
    );
}

function groupPlaces<Placed extends Pick<Target, "applicationId" | "environmentId">>(
    items: readonly Placed[],
): ReadonlyMap<string, readonly Placed[]> {
    const groups = new Map<string, Placed[]>();

    for (const item of items) {
        const key = `${item.applicationId}/${item.environmentId}`;
        const group: Placed[] | undefined = groups.get(key);

        if (group === undefined) {
            groups.set(key, [item]);
        } else {
            group.push(item);
        }
    }

    return groups;
}

interface TableProps {
    readonly nodes: readonly ScopeNode[];
    readonly targets: readonly Target[];
    readonly renderName: (node: ScopeNode) => ReactNode;
}

/** Ready against wanted for each scope and environment. Groups add up everything inside them. */
export function FleetTable({nodes, targets, renderName}: TableProps): ReactElement {
    const {id, environments, environment, holds} = useWorkspace();
    const columns: readonly Environment[] = environment === undefined ? environments : [environment];

    const {data} = useQuery({
        ...instancesQuery(id, {environmentId: environment?.id}),
        enabled: holds("instance.read"),
    });

    const placed: ReadonlyMap<string, readonly Target[]> = useMemo(() => groupPlaces(targets), [targets]);
    const running: ReadonlyMap<string, readonly Instance[]> = useMemo(() => groupPlaces(data ?? []), [data]);

    return (
        <Ledger label="Instances ready in each environment" columns={["Name", ...columns.map(column => column.name)]}>
            {nodes.map(node => {
                const applications: readonly ScopeNode[] = listApplications(node);

                return (
                    <tr key={node.scope.id}>
                        <Cell>
                            <span className="inline-flex items-baseline gap-2">
                                <Icon
                                    name={node.scope.kind === "group" ? "group" : "application"}
                                    className="self-center text-ink-mute"
                                />
                                {renderName(node)}
                                {node.scope.kind === "group" && (
                                    <span className="text-note text-ink-mute">{applications.length}</span>
                                )}
                            </span>
                        </Cell>
                        {columns.map(column => {
                            const keys: readonly string[] = applications.map(({scope}) => `${scope.id}/${column.id}`);

                            return (
                                <Cell key={column.id} label={column.name}>
                                    <TallyMark
                                        targets={keys.flatMap(key => placed.get(key) ?? [])}
                                        instances={keys.flatMap(key => running.get(key) ?? [])}
                                    />
                                </Cell>
                            );
                        })}
                    </tr>
                );
            })}
        </Ledger>
    );
}
