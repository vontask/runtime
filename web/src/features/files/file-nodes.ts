export type NodeKind = "folder" | "file" | "link" | "other";

/** One entry of a directory, whether it lies on a machine or in the configuration. */
export interface FileNode<T> {
    readonly path: string;
    readonly name: string;
    readonly kind: NodeKind;
    /** What the entry stands for. A folder that exists only because files lie beneath it stands for nothing. */
    readonly value: T | undefined;
}

/** The content of a folder. Undefined while it is unknown, and an error if it cannot be read. */
export type FolderContent<T> = readonly FileNode<T>[] | Error | undefined;

export interface TreeRow<T> {
    readonly node: FileNode<T>;
    readonly depth: number;
    /** Undefined for everything that cannot be opened in the tree. */
    readonly open: boolean | undefined;
    readonly state: "ready" | "pending" | "failed";
}

const ORDER = new Intl.Collator("en-AU", {numeric: true});

export function compareNodes<T>(left: FileNode<T>, right: FileNode<T>): number {
    return Number(right.kind === "folder") - Number(left.kind === "folder") || ORDER.compare(left.name, right.name);
}

/** Lists the folders above a path, from the outermost one. */
export function listParents(path: string): readonly string[] {
    const names: readonly string[] = path.split("/").slice(0, -1);

    return names.map((_, index) => names.slice(0, index + 1).join("/"));
}

export type FolderMap<T> = ReadonlyMap<string, readonly FileNode<T>[]>;

interface Listed<T> {
    readonly path: string;
    readonly value: T;
    /** A file, unless something else is given. */
    readonly kind?: NodeKind;
}

/** Turns complete paths into folders. The key of each folder is its path, and the key of the top is empty. */
export function buildFolders<T>(entries: readonly Listed<T>[]): FolderMap<T> {
    const folders = new Map<string, Map<string, FileNode<T>>>([["", new Map()]]);

    function place(path: string, kind: NodeKind, value: T | undefined): void {
        const slash: number = path.lastIndexOf("/");

        folders.get(path.slice(0, Math.max(0, slash)))?.set(path, {path, name: path.slice(slash + 1), kind, value});
    }

    function open(path: string): void {
        for (const folder of listParents(path)) {
            if (!folders.has(folder)) {
                folders.set(folder, new Map());

                place(folder, "folder", undefined);
            }
        }
    }

    for (const {path, value, kind = "file"} of entries) {
        open(path);

        if (kind === "folder" && !folders.has(path)) {
            folders.set(path, new Map());
        }

        place(path, kind, value);
    }

    return new Map([...folders].map(([path, nodes]) => [path, [...nodes.values()].sort(compareNodes)]));
}

/** Flattens the opened part of a tree into the rows that are drawn, in order. */
export function listRows<T>(
    read: (folder: string) => FolderContent<T>,
    opened: ReadonlySet<string>,
    folder = "",
    depth = 0,
): readonly TreeRow<T>[] {
    const content: FolderContent<T> = read(folder);

    if (content === undefined || content instanceof Error) {
        return [];
    }

    return content.flatMap((node): readonly TreeRow<T>[] => {
        if (node.kind !== "folder") {
            return [{node, depth, open: undefined, state: "ready"}];
        }

        if (!opened.has(node.path)) {
            return [{node, depth, open: false, state: "ready"}];
        }

        const inside: FolderContent<T> = read(node.path);
        const state = inside === undefined ? "pending" : inside instanceof Error ? "failed" : "ready";

        return [{node, depth, open: true, state}, ...listRows(read, opened, node.path, depth + 1)];
    });
}

/** Finds entries whose path contains every word. The words may lie in different folders of the path. */
export function matchPath(path: string, query: string): boolean {
    const target: string = path.toLowerCase();

    return query.toLowerCase().split(/\s+/).every(word => target.includes(word));
}
