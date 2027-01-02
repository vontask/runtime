import {createContext, use, useCallback, useEffect, useState, useSyncExternalStore} from "react";

import type {CodePosition} from "@/ui/code-position";

/**
 * Keeps what somebody has written and where they are in each file while another file, folder, or version is on the
 * screen. It lives in memory only, because a file may hold secrets, and ends with the page that created it.
 */
export interface FileKeep {
    readonly read: (owner: string, slot: string) => unknown;
    readonly write: (owner: string, slot: string, value: unknown) => void;
    /** Forgets everything about one file in one version of it, once it was saved or given up. */
    readonly forget: (owner: string) => void;
    /** Records whether an owner has unsaved work. */
    readonly mark: (owner: string, unsaved: boolean) => void;
    /** The owners with unsaved work. The same set is returned until it changes. */
    readonly unsaved: () => ReadonlySet<string>;
    readonly watch: (listener: () => void) => () => void;
}

export function createKeep(): FileKeep {
    const owners = new Map<string, Map<string, unknown>>();
    const listeners = new Set<() => void>();

    let marked: ReadonlySet<string> = new Set();

    function mark(owner: string, unsaved: boolean): void {
        if (marked.has(owner) === unsaved) {
            return;
        }

        const next = new Set(marked);

        if (unsaved) {
            next.add(owner);
        } else {
            next.delete(owner);
        }

        marked = next;

        listeners.forEach(listener => listener());
    }

    return {
        read: (owner, slot) => owners.get(owner)?.get(slot),
        write: (owner, slot, value) => {
            const slots: Map<string, unknown> = owners.get(owner) ?? new Map<string, unknown>();

            slots.set(slot, value);
            owners.set(owner, slots);
        },
        forget: owner => {
            owners.delete(owner);

            mark(owner, false);
        },
        mark,
        unsaved: () => marked,
        watch: listener => {
            listeners.add(listener);

            return () => listeners.delete(listener);
        },
    };
}

/** An editor outside a page that keeps its files still works. What it holds then ends with itself. */
export const KeepContext = createContext<FileKeep | undefined>(undefined);

/** Creates the store of a page, or takes part in the one that surrounds it. */
export function useKeep(): FileKeep {
    const shared: FileKeep | undefined = use(KeepContext);
    const [own] = useState(createKeep);

    return shared ?? own;
}

/** Names one version of one file, such as the live one or the one in the configuration. */
export function nameOwner(...parts: readonly (string | undefined)[]): string {
    return parts.map(part => part ?? "").join("\n");
}

type Update<T> = (next: T | ((current: T) => T)) => void;

/**
 * Works like `useState`, except that the value is still there when the component returns. An answer that arrives after
 * the component has left, such as that of a save, still updates what is kept. `resume` adapts a kept value to what has
 * changed since.
 */
export function useKept<T>(
    owner: string,
    slot: string,
    initial: () => T,
    resume?: (kept: T) => T,
): readonly [T, Update<T>] {
    const keep: FileKeep = useKeep();

    const [first] = useState<T>(() => {
        const stored: unknown = keep.read(owner, slot);

        if (stored === undefined) {
            return initial();
        }

        return resume === undefined ? stored as T : resume(stored as T);
    });

    const [value, setKeptValue] = useState<T>(first);

    // Another editor of the same owner that has just closed may have cleared the store.
    useEffect(() => {
        if (value !== undefined && keep.read(owner, slot) !== value) {
            keep.write(owner, slot, value);
        }
    }, [keep, owner, slot, value]);

    const update: Update<T> = useCallback(next => {
        const stored: unknown = keep.read(owner, slot);
        const current: T = stored === undefined ? first : stored as T;
        const result: T = typeof next === "function" ? (next as (current: T) => T)(current) : next;

        keep.write(owner, slot, result);

        setKeptValue(() => result);
    }, [keep, owner, slot, first]);

    return [value, update];
}

/** Reports unsaved work for as long as it exists, which includes the time after the editor has left the screen. */
export function useUnsaved(owner: string, unsaved: boolean): void {
    const keep: FileKeep = useKeep();

    useEffect(() => keep.mark(owner, unsaved), [keep, owner, unsaved]);
}

/** The owners with unsaved work, for a page that marks them in its tree. */
export function useMarked(keep: FileKeep): ReadonlySet<string> {
    return useSyncExternalStore(keep.watch, keep.unsaved);
}

export interface PlaceStore {
    readonly read: () => CodePosition | undefined;
    readonly write: (position: CodePosition) => void;
}

const PLACES = "places";

/** Keeps the place in a file by its path alone, so the live file and the one in the configuration share it. */
export function keepPlace(keep: FileKeep, path: string): PlaceStore {
    return {
        read: () => keep.read(PLACES, path) as CodePosition | undefined,
        write: position => keep.write(PLACES, path, position),
    };
}

/** Forgets an editor that closes without unsaved work, so that what was only read does not stay in memory. */
export function useCleanup(owner: string): void {
    const keep: FileKeep = useKeep();

    useEffect(() => () => {
        if (!keep.unsaved().has(owner)) {
            keep.forget(owner);
        }
    }, [keep, owner]);
}
