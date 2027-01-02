import {joinPath, splitPath} from "@/features/sessions/file-path";

import type {Item} from "./items";
import type {ItemKind} from "./layers";

/**
 * How the address names the open entry. The page of an instance names files as `path` and `file`, like its live files,
 * so both show the same one. Everywhere else the address holds the key of the item.
 */
export type AddressStyle = "item" | "file";

export interface ItemAddress {
    readonly path?: string | undefined;
    readonly file?: string | undefined;
    readonly item?: string | undefined;
}

/** Every part, so that none of the previous address remains. */
type WholeAddress = Readonly<Record<keyof ItemAddress, string | undefined>>;

export interface ItemPlace {
    /** The key of the open item. */
    readonly key: string | undefined;
    /** The folder that is shown while no item is open. */
    readonly folder: string;
}

export function parseKey(key: string | undefined): Pick<Item, "kind" | "path"> | undefined {
    const [, kind, path] = /^(file|variable|workload):(.+)$/s.exec(key ?? "") ?? [];

    return kind === undefined || path === undefined ? undefined : {kind: kind as ItemKind, path};
}

export function readPlace({path = "", file, item}: ItemAddress): ItemPlace {
    return {key: item ?? (file === undefined ? undefined : `file:${joinPath(path, file)}`), folder: path};
}

export function writeItem(key: string, style: AddressStyle): WholeAddress {
    const target = parseKey(key);

    if (style === "item" || target?.kind !== "file") {
        return {path: undefined, file: undefined, item: key};
    }

    const {folder, name} = splitPath(target.path);

    return {path: folder === "" ? undefined : folder, file: name, item: undefined};
}

export function writeFolder(path: string): WholeAddress {
    return {path: path === "" ? undefined : path, file: undefined, item: undefined};
}
