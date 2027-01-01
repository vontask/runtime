import {THEME_TOKEN_NAMES} from "../../../../../sdk/dashboard/src/protocol";
import type {ThemeMode, ThemeState, ThemeTokens} from "../../../../../sdk/dashboard/src/protocol";

interface ThemeReading {
    readonly mode: ThemeMode;
    readonly tokens: ThemeTokens;
}

/** Reads the dashboard's current mode and the documented design tokens from its root element. */
export function readTheme(): ThemeReading {
    const root: HTMLElement = document.documentElement;
    const styles: CSSStyleDeclaration = getComputedStyle(root);
    const mode: ThemeMode = root.dataset["theme"] === "dark" ? "dark" : "light";
    const tokens: Record<string, string> = {};

    for (const name of THEME_TOKEN_NAMES) {
        const value: string = styles.getPropertyValue(`--${name}`).trim();

        if (value !== "") {
            tokens[name] = value;
        }
    }

    return {mode, tokens};
}

/**
 * Calls the listener with the current theme immediately and again whenever the dashboard's mode, root style or
 * head stylesheets change the token values. Returns a disposer.
 */
export function subscribeTheme(listener: (theme: ThemeState) => void): () => void {
    let revision = 0;
    let signature = "";
    let active = true;

    function publish(): void {
        if (!active) {
            return;
        }

        const reading: ThemeReading = readTheme();
        const nextSignature: string = JSON.stringify(reading);

        if (nextSignature === signature) {
            return;
        }

        signature = nextSignature;
        revision += 1;
        listener({...reading, revision});
    }

    const root: HTMLElement = document.documentElement;
    const head: HTMLHeadElement | null = document.head;
    const observer: MutationObserver = new MutationObserver(publish);

    const media: MediaQueryList | undefined = typeof matchMedia === "function"
        ? matchMedia("(prefers-color-scheme: dark)")
        : undefined;

    publish();
    observer.observe(root, {attributes: true});

    if (head !== null) {
        observer.observe(head, {attributes: true, childList: true, characterData: true, subtree: true});
    }

    media?.addEventListener("change", publish);

    return () => {
        active = false;
        observer.disconnect();
        media?.removeEventListener("change", publish);
    };
}
