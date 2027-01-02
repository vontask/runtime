import {useQueries, useQueryClient} from "@tanstack/react-query";

import type {Schema} from "@/api/client";
import {listingQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {buildFolders, compareNodes, listParents, matchPath, type FileNode, type FolderContent} from "@/features/files/file-nodes";

import {joinPath, splitPath} from "./file-path";

export type Entry = Schema<"FileEntry">;
type Listing = Schema<"FileListing">;

/** Reads of several folders wait for each other beyond this number, because each one asks the machine. */
const READ_LIMIT = 4;

const NODES = new WeakMap<Listing, readonly FileNode<Entry>[]>();

/** Turns a listing into the entries of a tree, and only once, because a folder can hold thousands of them. */
function listNodes(folder: string, listing: Listing): readonly FileNode<Entry>[] {
    const known: readonly FileNode<Entry>[] | undefined = NODES.get(listing);

    if (known !== undefined) {
        return known;
    }

    const nodes: readonly FileNode<Entry>[] = listing.entries
        .map(entry => ({path: joinPath(folder, entry.name), name: entry.name, kind: entry.kind, value: entry}))
        .sort(compareNodes);

    NODES.set(listing, nodes);

    return nodes;
}

export interface LiveTree {
    readonly read: (folder: string) => FolderContent<Entry>;
    /** The folders to show open. All of those that hold a match are open while somebody filters. */
    readonly opened: ReadonlySet<string>;
    /** Explains why the top of the tree cannot be shown. */
    readonly error: Error | null;
    readonly retry: () => unknown;
}

interface TreeQuery {
    readonly instanceId: string;
    readonly volume: string | undefined;
    readonly opened: ReadonlySet<string>;
    readonly filter: string;
    readonly enabled: boolean;
}

/** Reads the top of a directory and each folder that is open, and nothing that nobody has looked into. */
export function useLiveTree({instanceId, volume, opened, filter, enabled}: TreeQuery): LiveTree {
    const {id} = useWorkspace();
    const client = useQueryClient();

    function peek(folder: string): Listing | undefined {
        return client.getQueryData(listingQuery(id, instanceId, {path: folder, volume}).queryKey);
    }

    /** A remembered folder may be gone, so it is read only once the folder above it lists it. */
    function checkListed(folder: string): boolean {
        const {folder: parent, name} = splitPath(folder);

        return peek(parent)?.entries.some(entry => entry.name === name && entry.kind === "folder") === true
            && (parent === "" || checkListed(parent));
    }

    const folders: readonly string[] = enabled ? ["", ...[...opened].filter(checkListed)] : [];
    const missing: readonly string[] = folders.filter(folder => peek(folder) === undefined);
    const waiting = new Set(missing.slice(READ_LIMIT));

    const results = useQueries({
        queries: folders.map(path => ({
            ...listingQuery(id, instanceId, {path, volume}),
            enabled: !waiting.has(path),
        })),
    });

    const contents = new Map(folders.map((folder, index): [string, FolderContent<Entry>] => {
        const {data, error} = results[index] ?? {};

        return [folder, data === undefined ? error ?? undefined : listNodes(folder, data)];
    }));

    const top = results[0];
    const shared = {error: top?.data === undefined ? top?.error ?? null : null, retry: () => top?.refetch()};

    if (filter.trim() === "") {
        return {...shared, read: folder => contents.get(folder), opened};
    }

    const matches = [...contents.values()]
        .flatMap(content => content === undefined || content instanceof Error ? [] : content)
        .filter(({path}) => matchPath(path, filter.trim()))
        .flatMap(({path, kind, value}) => value === undefined ? [] : [{path, kind, value}]);

    const found = buildFolders(matches);

    return {
        ...shared,
        read: folder => found.get(folder) ?? [],
        opened: new Set(matches.flatMap(({path}) => listParents(path))),
    };
}
