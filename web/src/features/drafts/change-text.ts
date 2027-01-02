import type {Schema} from "@/api/client";
import type {IconName} from "@/ui/icon";

type Change = Schema<"Change">;

export const KIND_ICONS: Readonly<Record<Schema<"EntryKind">, IconName>> = {
    file: "file",
    asset: "asset",
    patch: "patch",
    exclusion: "exclusion",
    variable: "variable",
    workload: "workload",
};

const KIND_VERBS: Readonly<Record<Schema<"EntryKind">, string>> = {
    file: "File",
    asset: "Asset",
    patch: "Override",
    exclusion: "Excluded",
    variable: "Variable",
    workload: "Container and resources",
};

/** Says what a change does to its entry, in a word or two. */
export function describeKind({delete: removed, conversion, entryId, kind}: Change): string {
    if (removed) {
        return "Removed";
    }

    if (conversion !== undefined) {
        return conversion === "secret" ? "Becomes a secret" : "Becomes plaintext";
    }

    return entryId === undefined && kind !== "exclusion" ? `New ${KIND_VERBS[kind].toLowerCase()}` : KIND_VERBS[kind];
}
