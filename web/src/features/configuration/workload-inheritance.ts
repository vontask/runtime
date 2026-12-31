import {useQueries, useQuery} from "@tanstack/react-query";
import {useMemo} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {entriesQuery, templateQuery, templateVersionQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {useDraft} from "@/features/drafts/working-draft";
import {readPin, type Pin} from "@/features/templates/template-definition";

import {listLayers} from "./layers";
import {listContributions, resolveWorkload, type Contribution} from "./workload-layers";

export interface Inheritance {
    /** Every layer that says something, from least to most specific. Undefined while loading. */
    readonly contributions: readonly Contribution[] | undefined;
    readonly error: Error | null;
    readonly retry: () => unknown;
}

/** The key of the template's contribution, which lies below every layer. */
export const TEMPLATE_KEY = "template";

/** What each layer above a scope, the scope itself, and the template they pin say about how its applications run. */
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

    const layers = useMemo(() => entries === undefined
        ? undefined
        : listContributions({node, layers: listLayers(node, environment), entries, changes, root}),
    [node, environment, entries, changes, root]);

    // Only the version that every layer together pins contributes anything, wherever it is pinned.
    const pin: Pin | undefined = readPin(resolveWorkload(layers ?? []));
    const enabled: boolean = pin !== undefined;
    const template = useQuery({...templateQuery(id, pin?.id ?? ""), enabled});
    const version = useQuery({...templateVersionQuery(id, pin?.id ?? "", pin?.version ?? 0), enabled});

    const contributions = useMemo(() => {
        if (!enabled || layers === undefined) {
            return layers;
        }

        if (template.data === undefined || version.data === undefined) {
            return undefined;
        }

        return [
            {
                key: TEMPLATE_KEY,
                label: `${template.data.name} v${version.data.version}`,
                workload: version.data.definition?.workload ?? {},
            },
            ...layers,
        ];
    }, [enabled, layers, template.data, version.data]);

    return {
        contributions,
        error: error ?? template.error ?? version.error,
        retry: () => Promise.all([retry(), ...(enabled ? [template.refetch(), version.refetch()] : [])]),
    };
}
