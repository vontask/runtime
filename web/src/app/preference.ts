import {useCallback, useSyncExternalStore} from "react";

const PREFIX = "runtime.";

const listeners = new Set<() => void>();

/** Reads a per-browser convenience. Storage can be blocked, so callers always need a default. */
export function readPreference(key: string): string | undefined {
    try {
        return localStorage.getItem(PREFIX + key) ?? undefined;
    } catch {
        return undefined;
    }
}

export function writePreference(key: string, value: string | undefined): void {
    try {
        if (value === undefined) {
            localStorage.removeItem(PREFIX + key);
        } else {
            localStorage.setItem(PREFIX + key, value);
        }
    } catch {
        return;
    }

    listeners.forEach(listener => listener());
}

function watchPreferences(listener: () => void): () => void {
    listeners.add(listener);

    addEventListener("storage", listener);

    return () => {
        listeners.delete(listener);

        removeEventListener("storage", listener);
    };
}

export function usePreference(key: string): [string | undefined, (value: string | undefined) => void] {
    const value: string | undefined = useSyncExternalStore(watchPreferences, () => readPreference(key));
    const update = useCallback((next: string | undefined) => writePreference(key, next), [key]);

    return [value, update];
}
