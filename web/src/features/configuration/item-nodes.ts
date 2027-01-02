import {
    buildFolders,
    matchPath,
    type FileNode,
    type FolderContent,
    type FolderMap,
} from "@/features/files/file-nodes";

import type {Item} from "./items";

/** No path of a file has an empty part, so these never collide with one. */
export const VARIABLES = "//variables";

const WORKLOAD = "//workload";

/** What the page calls the workload, which has no path. */
export const WORKLOAD_NAME = "Container and resources";

/** The place of an item among the files, where the variables share a folder of their own. */
export function identifyNode({kind, path}: Item): string {
    switch (kind) {
        case "file":
            return path;
        case "variable":
            return `${VARIABLES}/${path}`;
        case "workload":
            return WORKLOAD;
    }
}

/** How somebody would search for an item, by the words on the screen. */
function nameItem({kind, path}: Item): string {
    return kind === "workload" ? `${WORKLOAD_NAME} workload how it runs` : path;
}

export interface ItemNodes {
    readonly read: (folder: string) => FolderContent<Item>;
    readonly folders: FolderMap<Item>;
}

/** Lays the configuration out as folders. What is not a file comes first, because there is little of it. */
export function layItems(items: readonly Item[], filter: string): ItemNodes {
    const words: string = filter.trim();
    const shown: readonly Item[] = words === "" ? items : items.filter(item => matchPath(nameItem(item), words));
    const files = buildFolders(shown.filter(({kind}) => kind === "file").map(item => ({path: item.path, value: item})));

    function draw(item: Item, name: string): FileNode<Item> {
        return {path: identifyNode(item), name, kind: "file", value: item};
    }

    const variables: readonly FileNode<Item>[] = shown
        .filter(({kind}) => kind === "variable")
        .map(item => draw(item, item.path));

    const top: readonly FileNode<Item>[] = [
        ...shown.filter(({kind}) => kind === "workload").map(item => draw(item, WORKLOAD_NAME)),
        ...(variables.length === 0
            ? []
            : [{path: VARIABLES, name: "Variables", kind: "folder" as const, value: undefined}]),
        ...files.get("") ?? [],
    ];

    const folders = new Map([...files, ["", top] as const, [VARIABLES, variables] as const]);

    return {read: folder => folders.get(folder), folders};
}
