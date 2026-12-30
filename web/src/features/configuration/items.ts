import type {Schema} from "@/api/client";

import {resolveKind, type Held, type ItemKind, type Provenance} from "./layers";

/** One file, variable, or workload as the reader sees it, with everything that contributes to it. */
export interface Item {
    /** Also the `item` search parameter, such as `file:config/server.yaml`. */
    readonly key: string;
    readonly kind: ItemKind;
    readonly path: string;
    readonly provenance: readonly Provenance[];
    readonly held: readonly Held[];
    readonly file: Schema<"EffectiveFile"> | undefined;
    readonly variable: Schema<"EffectiveVariable"> | undefined;
}

function describeHeld(held: readonly Held[]): readonly Provenance[] {
    return held
        .filter(({change}) => change?.delete !== true)
        .toSorted((left, right) => Number(left.environmentId !== undefined) - Number(right.environmentId !== undefined))
        .map(({scopeId, environmentId, kind, entry, change}) => ({
            scopeId,
            scopePath: "",
            kind,
            mandatory: (change ?? entry)?.mandatory ?? false,
            ...(environmentId === undefined ? {} : {environmentId}),
            ...(entry === undefined ? {} : {entryId: entry.id, revision: entry.revision}),
            ...(change === undefined ? {} : {changeId: change.id}),
        }));
}

/** Joins the resolved result with what the scope holds. Without a result, only held entries are listed. */
export function buildItems(held: readonly Held[], effective: Schema<"Effective"> | undefined): readonly Item[] {
    const groups = new Map<string, Held[]>();

    for (const entry of held) {
        const key = `${resolveKind(entry.kind)}:${entry.path}`;
        const group: Held[] | undefined = groups.get(key);

        if (group === undefined) {
            groups.set(key, [entry]);
        } else {
            group.push(entry);
        }
    }

    const items: Item[] = [];

    function add(kind: ItemKind, path: string, details: Pick<Item, "provenance"> & Partial<Item>): void {
        const key = `${kind}:${path}`;

        items.push({key, kind, path, held: groups.get(key) ?? [], file: undefined, variable: undefined, ...details});

        groups.delete(key);
    }

    if (effective !== undefined) {
        effective.files.forEach(file => add("file", file.path, {file, provenance: file.provenance}));

        effective.variables.forEach(item => add("variable", item.name, {
            variable: item,
            provenance: [item.provenance],
        }));

        if (effective.workloadProvenance.length > 0) {
            add("workload", "workload", {provenance: effective.workloadProvenance});
        }
    }

    // What remains is held here without appearing in the result, such as an exclusion.
    for (const [key, group] of [...groups]) {
        const colon: number = key.indexOf(":");

        add(key.slice(0, colon) as ItemKind, key.slice(colon + 1), {provenance: describeHeld(group)});
    }

    return items.sort((left, right) => left.path.localeCompare(right.path));
}
