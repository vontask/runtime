import type {Item} from "./items";
import {createKey, nameLayer, type EntryKind, type Layer, type Provenance} from "./layers";

/** What the viewed place itself does to an item, apart from a draft. */
export type ItemStanding = "inherited" | "own" | "override" | "excluded";

export type ItemDraft = "added" | "changed" | "removed";

export interface ItemState {
    /** Undefined for an item that exists only as a request to write it. */
    readonly standing: ItemStanding | undefined;
    readonly draft: ItemDraft | undefined;
    /** A layer above forbids changes below it. */
    readonly mandatory: boolean;
    /** What an instance runs differs from what is published. Undefined if that is unknown. */
    readonly deployed: boolean | undefined;
}

/** The digest of every file in the release that an instance runs. */
export type DeployedFiles = ReadonlyMap<string, string>;

function findDraft({held, provenance}: Item): ItemDraft | undefined {
    const changes = held.flatMap(({entry, change}) => change === undefined ? [] : [{entry, change}]);

    if (changes.length === 0) {
        return provenance.some(({changeId}) => changeId !== undefined) ? "changed" : undefined;
    }

    if (changes.every(({change}) => change.delete)) {
        return "removed";
    }

    return changes.every(({entry}) => entry === undefined) && held.every(({entry}) => entry === undefined)
        ? "added"
        : "changed";
}

export function assessItem(item: Item, scopeId: string, files?: DeployedFiles): ItemState {
    const {kind, path, provenance, file} = item;
    const last: Provenance | undefined = provenance.at(-1);
    const here: number = provenance.filter(source => source.scopeId === scopeId).length;
    const draft: ItemDraft | undefined = findDraft(item);

    function findStanding(): ItemStanding | undefined {
        if (last === undefined) {
            return undefined;
        }

        if (last.kind === "exclusion") {
            return "excluded";
        }

        if (here === 0) {
            return "inherited";
        }

        return here === provenance.length ? "own" : "override";
    }

    return {
        standing: findStanding(),
        draft,
        mandatory: provenance.some(source => source.mandatory && source.scopeId !== scopeId),
        deployed: kind !== "file" || files === undefined || draft !== undefined || file === undefined
            ? undefined
            : files.get(path) === file.digest,
    };
}

function describeStep(kind: EntryKind, first: boolean): string {
    if (first) {
        return kind === "exclusion" ? "Left out in" : "Set in";
    }

    switch (kind) {
        case "patch":
            return "changed in";
        case "exclusion":
            return "left out in";
        case "file":
        case "asset":
            return "replaced in";
        case "variable":
        case "workload":
            return "changed in";
    }
}

/** Tells in one line where an item comes from, such as "Set in Survival, then changed in Northreach". */
export function describeOrigin(
    provenance: readonly Provenance[],
    layers: readonly Layer[],
    root: string,
): string {
    const names = new Map(layers.map(layer => [layer.key, nameLayer(layer, root)]));

    const steps: readonly string[] = provenance.map(({kind, scopeId, environmentId}, index) => {
        const name: string = names.get(createKey(scopeId, environmentId)) ?? "a place that you cannot see";

        return `${describeStep(kind, index === 0)} ${name}`;
    });

    return steps.length === 0 ? "Not set anywhere yet" : steps.join(", then ");
}

/** Names the place that decided the item, which is the last one that contributed to it. */
export function nameDecider(provenance: readonly Provenance[], layers: readonly Layer[], root: string): string {
    const last: Provenance | undefined = provenance.at(-1);

    const layer: Layer | undefined = last === undefined
        ? undefined
        : layers.find(({key}) => key === createKey(last.scopeId, last.environmentId));

    return layer === undefined ? "" : nameLayer(layer, root);
}
