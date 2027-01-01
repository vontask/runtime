/** Safe mode switches themes and plugin frames off for this tab and survives navigation within it. */

export const SAFE_MODE_KEY = "runtime.safe-mode";
export const SAFE_MODE_PARAM = "safe-mode";

const LAST_WORKSPACE_KEY = "runtime.last-workspace";

export interface ModeStorage {
    getItem(key: string): string | null;
    setItem(key: string, value: string): void;
    removeItem(key: string): void;
}

function memoryStorage(): ModeStorage {
    const values = new Map<string, string>();

    return {
        getItem: key => values.get(key) ?? null,
        setItem: (key, value) => {
            values.set(key, value);
        },
        removeItem: key => {
            values.delete(key);
        },
    };
}

/** Keeps working when storage is blocked, as it can be in a private window or under a strict policy. */
export function modeStorage(): ModeStorage {
    try {
        return window.sessionStorage;
    } catch {
        return memoryStorage();
    }
}

export function hasSafeModeParam(search: string): boolean {
    const value: string | null = new URLSearchParams(search).get(SAFE_MODE_PARAM);

    return value === "1" || value === "true";
}

/**
 * Decides safe mode from the address first, so `?safe-mode=1` takes effect before anything asks for a theme, and keeps
 * the choice in session storage so later navigation in the same tab stays safe.
 */
export function readSafeMode(search: string, storage: ModeStorage = modeStorage()): boolean {
    if (hasSafeModeParam(search)) {
        try {
            storage.setItem(SAFE_MODE_KEY, "1");
        } catch {
            // The in-memory flag below still covers this page when storage is unavailable.
        }

        return true;
    }

    try {
        return storage.getItem(SAFE_MODE_KEY) === "1";
    } catch {
        return false;
    }
}

export function leaveSafeMode(storage: ModeStorage = modeStorage()): void {
    try {
        storage.removeItem(SAFE_MODE_KEY);
    } catch {
        // Nothing is stored when storage is blocked.
    }
}

/** The current address with safe mode requested, keeping every existing query parameter and the fragment. */
export function safeModeUrl(href: string): string {
    const url: URL = new URL(href, "http://runtime.local");

    url.searchParams.set(SAFE_MODE_PARAM, "1");

    return url.pathname + url.search + url.hash;
}

/** The current address without the safe mode parameter, keeping everything else. */
export function leaveSafeModeUrl(href: string): string {
    const url: URL = new URL(href, "http://runtime.local");

    url.searchParams.delete(SAFE_MODE_PARAM);

    return url.pathname + url.search + url.hash;
}

export function rememberWorkspace(slug: string): void {
    try {
        window.sessionStorage.setItem(LAST_WORKSPACE_KEY, slug);
    } catch {
        // Remembering the last workspace is only a convenience for the safe mode bar.
    }
}

export function lastWorkspace(): string | undefined {
    try {
        const slug: string | null = window.sessionStorage.getItem(LAST_WORKSPACE_KEY);

        return slug === null || slug === "" ? undefined : slug;
    } catch {
        return undefined;
    }
}

/** The workspace slug carried by a dashboard path, when the path names one rather than an entrance page. */
export function workspaceFromPath(pathname: string): string | undefined {
    const [first] = pathname.split("/").filter(segment => segment !== "");

    if (first === undefined || first === "sign-in" || first === "setup" || first === "-") {
        return undefined;
    }

    return first;
}

/** Whether the application should request the active theme. Safe mode never does. */
export function loadsTheme(safeMode: boolean): boolean {
    return !safeMode;
}

export interface ShortcutKeys {
    readonly altKey: boolean;
    readonly ctrlKey: boolean;
    readonly metaKey: boolean;
    readonly shiftKey: boolean;
    readonly key: string;
}

/** Alt and Shift together with S enters safe mode from any page, even when a theme has hidden the links to it. */
export function isSafeModeShortcut(event: ShortcutKeys): boolean {
    return event.altKey && event.shiftKey && !event.ctrlKey && !event.metaKey && event.key.toLowerCase() === "s";
}

export function enterSafeMode(): void {
    try {
        modeStorage().setItem(SAFE_MODE_KEY, "1");
    } catch {
        // The safe-mode parameter on the address still takes effect on the next page load.
    }

    window.location.assign(safeModeUrl(window.location.href));
}
