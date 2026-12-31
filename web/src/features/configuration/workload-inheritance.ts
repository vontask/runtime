import {useQueries} from "@tanstack/react-query";
import {useMemo} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {entriesQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {useDraft} from "@/features/drafts/working-draft";

import {listLayers} from "./layers";
import {listContributions, type Contribution} from "./workload-layers";

export interface Inheritance {
    /** Every layer that says something, from least to most specific. Undefined while loading. */
    readonly contributions: readonly Contribution[] | undefined;
    readonly error: Error | null;
    readonly retry: () => unknown;
}

/** What each layer above a scope, and the scope itself, says about how its applications run. */
export function useInheritance(node: ScopeNode, environment: Environment | undefined): Inheritance {
    const {id, name: root} = useWorkspace();
    const {changes} = useDraft();

    const {entries, error, retry} = useQueries({
        queries: traceLineage(node).map(({scope}) => entriesQuery(id, scope.id)),
        combine: results => ({
            entries: results.some(result => result.data === undefined)
                ? undefined
                : results.flatMap<Schema<"Entry">>(result => result.data ?? []),
            error: results.find(result => result.data === undefined && result.error !== null)?.error ?? null,
            retry: () => Promise.all(results.map(result => result.refetch())),
        }),
    });

    const contributions = useMemo(() => entries === undefined
        ? undefined
        : listContributions({node, layers: listLayers(node, environment), entries, changes, root}),
    [node, environment, entries, changes, root]);

    return {contributions, error, retry};
}
