import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";

import {mergeHeld, nameLayer, type Layer} from "./layers";

/** A JSON object whose fields nobody has checked yet. */
export type Fields = Readonly<Record<string, unknown>>;

/** What one layer says about how an application runs. */
export interface Contribution {
    readonly key: string;
    readonly label: string;
    readonly workload: Fields;
}

/** A value with the name of the layer that decided it. */
export interface Origin {
    readonly value: unknown;
    readonly label: string;
}

export function isFields(value: unknown): value is Fields {
    return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** Applies a JSON Merge Patch, as the server does when it combines layers. */
export function mergeFields(base: unknown, patch: Fields): Fields {
    const merged = new Map<string, unknown>(isFields(base) ? Object.entries(base) : []);

    for (const [name, change] of Object.entries(patch)) {
        if (change === null) {
            merged.delete(name);
        } else {
            merged.set(name, isFields(change) ? mergeFields(merged.get(name), change) : change);
        }
    }

    return Object.fromEntries(merged);
}

export function resolveWorkload(contributions: readonly Contribution[]): Fields {
    return contributions.reduce<Fields>((result, {workload}) => mergeFields(result, workload), {});
}

/** Whether a layer says anything about a field, including that it removes the field or something around it. */
function mentionsField(workload: Fields, path: readonly string[]): boolean {
    let current: unknown = workload;

    for (const name of path) {
        if (!isFields(current)) {
            return true;
        }

        if (!Object.hasOwn(current, name)) {
            return false;
        }

        current = current[name];
    }

    return true;
}

/** Undefined when the layers together leave the field unset. */
export function findOrigin(contributions: readonly Contribution[], path: readonly string[]): Origin | undefined {
    const value: unknown = path.reduce<unknown>(
        (current, name) => isFields(current) ? current[name] : undefined,
        resolveWorkload(contributions),
    );

    const layer: Contribution | undefined = contributions.findLast(({workload}) => mentionsField(workload, path));

    return value === undefined || layer === undefined ? undefined : {value, label: layer.label};
}

interface Selection {
    readonly include?: readonly string[] | undefined;
    readonly exclude?: readonly string[] | undefined;
}

/** Whether an entry reaches a scope. A group cannot say yet what an inclusion of one of its members means for it. */
function reachesScope({include = [], exclude = []}: Selection, lineage: ReadonlySet<string>): boolean {
    return (include.length === 0 || include.some(id => lineage.has(id))) && !exclude.some(id => lineage.has(id));
}

interface Source {
    readonly node: ScopeNode;
    readonly layers: readonly Layer[];
    readonly entries: readonly Schema<"Entry">[];
    readonly changes: readonly Schema<"Change">[];
    /** The name of the workspace, which stands for its root scope. */
    readonly root: string;
}

/** The workload of every layer that reaches a scope, with the working draft applied, from least to most specific. */
export function listContributions({node, layers, entries, changes, root}: Source): readonly Contribution[] {
    const lineage: ReadonlySet<string> = new Set(traceLineage(node).map(({scope}) => scope.id));

    return layers.flatMap(layer => {
        const scopeId: string = layer.node.scope.id;

        const held = mergeHeld(scopeId, entries.filter(entry => entry.scopeId === scopeId), changes).find(item =>
            item.kind === "workload" && item.environmentId === layer.environment?.id);

        const source = held?.change ?? held?.entry;

        return source?.workload === undefined || held?.change?.delete === true || !reachesScope(source, lineage)
            ? []
            : [{key: layer.key, label: nameLayer(layer, root), workload: source.workload}];
    });
}
