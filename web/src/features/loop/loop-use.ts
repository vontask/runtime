import {useQuery} from "@tanstack/react-query";

import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {policiesQuery, undecidedQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";

import {groupChanges} from "./loop-actions";
import {DECISION_STATES} from "./loop-text";

type Policy = Schema<"Policy">;

interface Subject {
    readonly node: ScopeNode | undefined;
    readonly environmentId?: string | undefined;
    readonly instanceId?: string | undefined;
}

/** Whether a loop policy above, at, or below a place can concern it. */
export function concernsPlace(policy: Policy, {node, environmentId, instanceId}: Subject): boolean {
    if (policy.kind !== "loop" || node === undefined) {
        return false;
    }

    const above: boolean = traceLineage(node).some(({scope}) => scope.id === policy.scopeId);
    const below: boolean = instanceId === undefined && holdsScope(node, policy.scopeId);

    return (above || below)
        && (environmentId === undefined || policy.environmentId === undefined || policy.environmentId === environmentId)
        && (instanceId === undefined || policy.instanceId === undefined || policy.instanceId === instanceId);
}

function holdsScope(node: ScopeNode, scopeId: string): boolean {
    return node.children.some(child => child.scope.id === scopeId || holdsScope(child, scopeId));
}

/** Whether Loop does anything at a place. A workspace without such a policy sees nothing of it. */
export function useConcerned(subject: Subject): boolean {
    const {id, holds} = useWorkspace();
    const {data} = useQuery({...policiesQuery(id), enabled: holds("config.read")});

    return data?.some(policy => concernsPlace(policy, subject)) ?? false;
}

export interface Undecided {
    readonly count: number;
    /** More changes wait than one request returns. */
    readonly partial: boolean;
}

/** The changes that wait for a person, or undefined where Loop is not used. */
export function useUndecided(): Undecided | undefined {
    const {id, tree} = useWorkspace();
    const enabled: boolean = useConcerned({node: tree.root});
    const {data} = useQuery({...undecidedQuery(id, DECISION_STATES), enabled});

    return data === undefined
        ? undefined
        : {count: groupChanges(data.items).length, partial: data.nextCursor !== undefined};
}

export function writeCount({count, partial}: Undecided): string {
    return partial || count > 99 ? "99+" : String(count);
}
