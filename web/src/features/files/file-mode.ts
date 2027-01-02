import {useEffect, useMemo} from "react";

import {usePreference} from "@/app/preference";

import {listParents} from "./file-nodes";

/** A project tree beside the open file, or one folder at a time in the whole width. */
export type FileMode = "tree" | "explorer";

export function useMode(): readonly [FileMode, (mode: FileMode) => void] {
    const [stored, storeMode] = usePreference("files.mode");

    return [stored === "explorer" ? "explorer" : "tree", storeMode];
}

/** More folders than this are forgotten from the oldest on, so the preference stays small. */
const MEMORY_LIMIT = 200;

export interface OpenFolders {
    readonly opened: ReadonlySet<string>;
    readonly toggle: (folder: string) => void;
    readonly reveal: (folders: readonly string[]) => void;
    readonly collapse: () => void;
}

/**
 * Remembers which folders of a tree are open. Everything that shows the same application shares them, so a folder that
 * is open among the live files is also open in the configuration. Opening a file opens the folders above it once.
 */
export function useFolders(name: string, selected: string | undefined): OpenFolders {
    const [stored, storeFolders] = usePreference(`files.open.${name}`);

    const opened: ReadonlySet<string> = useMemo(
        () => new Set(stored === undefined || stored === "" ? [] : stored.split("\n")),
        [stored],
    );

    function write(folders: Iterable<string>): void {
        storeFolders([...folders].slice(-MEMORY_LIMIT).join("\n"));
    }

    function toggle(folder: string): void {
        const next = new Set(opened);

        if (!next.delete(folder)) {
            next.add(folder);
        }

        write(next);
    }

    function reveal(folders: readonly string[]): void {
        if (folders.some(folder => !opened.has(folder))) {
            write(new Set([...opened, ...folders]));
        }
    }

    useEffect(() => {
        if (selected !== undefined) {
            reveal(listParents(selected).filter(folder => folder !== ""));
        }
        // Somebody may close the folder of the open file again, so only another file opens it.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [selected, name]);

    return {opened, toggle, reveal, collapse: () => write([])};
}
