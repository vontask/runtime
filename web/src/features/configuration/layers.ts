import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import type {Environment} from "@/app/workspace";
import type {Stratum} from "@/ui/strata";

export type EntryKind = Schema<"EntryKind">;
export type Provenance = Schema<"Provenance">;

/** One position in the resolution order: a scope, optionally narrowed to an environment. */
export interface Layer {
    readonly key: string;
    readonly node: ScopeNode;
    readonly environment: Environment | undefined;
    readonly here: boolean;
}

export function createKey(scopeId: string, environmentId: string | undefined): string {
    return `${scopeId}/${environmentId ?? ""}`;
}

/** Layers from least to most specific, as resolution applies them. */
export function listLayers(node: ScopeNode, environment: Environment | undefined): readonly Layer[] {
    return traceLineage(node).flatMap(ancestor => {
        const scopeId: string = ancestor.scope.id;
        const here: boolean = ancestor === node;
        const general: Layer = {key: createKey(scopeId, undefined), node: ancestor, environment: undefined, here};

        return environment === undefined
            ? [general]
            : [general, {key: createKey(scopeId, environment.id), node: ancestor, environment, here}];
    });
}

export function nameLayer({node, environment}: Layer, root: string): string {
    const name: string = node.scope.kind === "root" ? root : node.scope.name;

    return environment === undefined ? name : `${name} in ${environment.name}`;
}

/** Marks the layers that contributed. The last one decided the result. */
export function drawStrata(
    layers: readonly Layer[],
    provenance: readonly Provenance[],
    root: string,
): readonly Stratum[] {
    const contributors: readonly string[] = provenance.map(item => createKey(item.scopeId, item.environmentId));
    const winner: string | undefined = contributors.at(-1);

    return layers.map(layer => ({
        key: layer.key,
        label: nameLayer(layer, root),
        environment: layer.environment !== undefined,
        here: layer.here,
        state: layer.key === winner ? "wins" : contributors.includes(layer.key) ? "adds" : "absent",
    }));
}

export type ItemKind = "file" | "variable" | "workload";

/** Files, assets, patches, and exclusions compete for one path, so they are one item to a reader. */
export function resolveKind(kind: EntryKind): ItemKind {
    return kind === "asset" || kind === "patch" || kind === "exclusion" ? "file" : kind;
}

/** Something held at the viewed scope, as published and as the working draft would change it. */
export interface Held {
    readonly key: string;
    readonly scopeId: string;
    readonly environmentId: string | undefined;
    readonly kind: EntryKind;
    readonly path: string;
    readonly entry: Schema<"Entry"> | undefined;
    readonly change: Schema<"Change"> | undefined;
}

type Keyed = Pick<Schema<"Entry">, "scopeId" | "environmentId" | "kind" | "path">;

function identify({scopeId, environmentId, kind, path}: Keyed): string {
    return `${createKey(scopeId, environmentId)}/${kind}/${path}`;
}

export function mergeHeld(
    scopeId: string,
    entries: readonly Schema<"Entry">[],
    changes: readonly Schema<"Change">[],
): readonly Held[] {
    const held = new Map<string, Held>();

    for (const entry of entries) {
        if (!entry.deleted) {
            const {environmentId, kind, path} = entry;
            const key: string = identify(entry);

            held.set(key, {key, scopeId, environmentId, kind, path, entry, change: undefined});
        }
    }

    for (const change of changes) {
        if (change.scopeId === scopeId) {
            const {environmentId, kind, path} = change;
            const key: string = identify(change);

            held.set(key, {key, scopeId, environmentId, kind, path, entry: held.get(key)?.entry, change});
        }
    }

    return [...held.values()].sort((left, right) => left.path.localeCompare(right.path));
}

/** Settings that decide how an entry reaches descendants. */
export interface Reach {
    readonly mandatory: boolean;
    readonly include: readonly string[];
    readonly exclude: readonly string[];
    /** A limited reach without a choice. Saving it would reach everything instead. */
    readonly incomplete?: boolean;
}

export function readReach(held: Held | undefined): Reach {
    const {mandatory = false, include = [], exclude = []} = held?.change ?? held?.entry ?? {};

    return {mandatory, include, exclude};
}

const FORMATS: Readonly<Record<string, string>> = {
    yaml: "YAML",
    yml: "YAML",
    json: "JSON",
    toml: "TOML",
    properties: "Properties",
};

/** The structured format a semantic patch would use, judged by extension as the server does. */
export function detectFormat(path: string): string | undefined {
    return FORMATS[path.slice(path.lastIndexOf(".") + 1).toLowerCase()];
}

const UNITS = ["B", "KiB", "MiB", "GiB", "TiB"] as const;

export function formatBytes(size: number): string {
    let value: number = size;
    let index = 0;

    while (value >= 1024 && index < UNITS.length - 1) {
        value /= 1024;
        index++;
    }

    return `${value >= 100 || Number.isInteger(value) ? Math.round(value) : value.toFixed(1)} ${UNITS[index]}`;
}
