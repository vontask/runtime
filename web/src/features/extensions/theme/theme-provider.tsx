import {useQuery} from "@tanstack/react-query";
import {createContext, use, useCallback, useEffect, useMemo, useState} from "react";

import type {ReactElement, ReactNode} from "react";

import {api, type Schema} from "@/api/client";

import {loadsTheme, modeStorage, readSafeMode, type ModeStorage} from "../safe-mode";
import {
    clearPreviewRecord,
    readPreviewRecord,
    themeKey,
    themeTokenCss,
    writePreviewRecord,
    type AppearanceTheme,
    type PreviewRecord,
} from "./theme-state";

const TOKENS_ID = "runtime-theme-tokens";
const LINK_ID = "runtime-theme-stylesheet";
const INLINE_ID = "runtime-theme-css";
const THEME_WAIT_MS = 700;

function storageOrUndefined(): ModeStorage | undefined {
    try {
        return window.localStorage;
    } catch {
        return undefined;
    }
}

function elementById<T extends HTMLElement>(id: string): T | null {
    return document.getElementById(id) as T | null;
}

function removeElement(id: string): void {
    elementById(id)?.remove();
}

function setStyleText(id: string, text: string): void {
    removeElement(id);

    if (text === "") {
        return;
    }

    const style: HTMLStyleElement = document.createElement("style");

    style.id = id;
    style.textContent = text;
    document.head.append(style);
}

function clearThemeElements(): void {
    removeElement(TOKENS_ID);
    removeElement(LINK_ID);
    removeElement(INLINE_ID);
}

function activeAppearance(theme: Schema<"ExtensionActiveTheme"> | undefined): AppearanceTheme | undefined {
    if (theme === undefined) {
        return undefined;
    }

    return {
        versionId: theme.versionId,
        packageId: theme.packageId,
        version: theme.version,
        digest: theme.digest,
        light: theme.light,
        dark: theme.dark,
        ...(theme.css === undefined ? {} : {css: theme.css}),
        ...(theme.cssUrl === undefined ? {} : {cssUrl: theme.cssUrl}),
    };
}

export interface ThemePreviewValue {
    readonly safeMode: boolean;
    readonly paintReady: boolean;
    readonly preview: PreviewRecord | undefined;
    readonly draft: AppearanceTheme | undefined;
    readonly startPreview: (theme: AppearanceTheme) => void;
    readonly endPreview: () => void;
    readonly startDraft: (theme: AppearanceTheme) => void;
    readonly endDraft: () => void;
}

const PreviewContext = createContext<ThemePreviewValue | undefined>(undefined);

export const activeThemeQuery = {
    queryKey: ["extension-active-theme"] as const,
    queryFn: ({signal}: {readonly signal: AbortSignal}): Promise<AppearanceTheme | undefined> =>
        unwrapActiveTheme(api.GET("/extensions/theme/active", {signal})).then(activeAppearance),
    retry: false,
    staleTime: 30_000,
};

interface ThemeOutcome {
    readonly response: Response;
    readonly data?: Schema<"ExtensionActiveTheme"> | null;
}

async function unwrapActiveTheme(request: Promise<ThemeOutcome>): Promise<Schema<"ExtensionActiveTheme"> | undefined> {
    try {
        const outcome = await request;

        if (!outcome.response.ok || outcome.response.status === 204 || outcome.data === undefined
            || outcome.data === null) {
            return undefined;
        }

        return outcome.data;
    } catch {
        return undefined;
    }
}

export function ThemeProvider({children}: {readonly children: ReactNode}): ReactElement {
    const [safeMode] = useState<boolean>(() => readSafeMode(window.location.search, modeStorage()));
    const [paintReady, setPaintReady] = useState<boolean>(() => !loadsTheme(safeMode));
    const [failedKey, setFailedKey] = useState<string>("");

    const [preview, setPreview] = useState<PreviewRecord | undefined>(() => {
        const storage: ModeStorage | undefined = storageOrUndefined();

        return safeMode || storage === undefined ? undefined : readPreviewRecord(storage, Date.now());
    });

    const [draft, setDraft] = useState<AppearanceTheme | undefined>();
    const result = useQuery({...activeThemeQuery, enabled: loadsTheme(safeMode)});

    const serverTheme: AppearanceTheme | undefined = result.data;

    const chosen: AppearanceTheme | undefined = draft ?? preview?.theme ?? serverTheme;
    const chosenKey: string = themeKey(chosen);
    const applied: AppearanceTheme | undefined = chosenKey !== "" && chosenKey === failedKey ? undefined : chosen;
    const appliedKey: string = themeKey(applied);
    const waiting: boolean = loadsTheme(safeMode) && draft === undefined && preview === undefined && result.isPending;

    useEffect(() => {
        const timer = setTimeout(() => setPaintReady(true), THEME_WAIT_MS);

        return () => clearTimeout(timer);
    }, []);

    useEffect(() => {
        clearThemeElements();

        if (safeMode || waiting) {
            return;
        }

        if (applied === undefined) {
            // eslint-disable-next-line react-hooks/set-state-in-effect -- The gate opens once no theme applies.
            setPaintReady(true);

            return;
        }

        setStyleText(TOKENS_ID, themeTokenCss(applied));

        if (applied.cssUrl !== undefined && applied.cssUrl !== "") {
            const link: HTMLLinkElement = document.createElement("link");

            link.id = LINK_ID;
            link.rel = "stylesheet";
            link.href = applied.cssUrl;
            link.dataset["runtimeTheme"] = "true";
            link.onload = () => setPaintReady(true);

            link.onerror = () => {
                setFailedKey(chosenKey);
                setPaintReady(true);
            };

            document.head.append(link);

            return;
        }

        setStyleText(INLINE_ID, applied.css ?? "");
        setPaintReady(true);
    }, [safeMode, waiting, applied, appliedKey, chosenKey]);

    useEffect(() => {
        if (preview === undefined) {
            return;
        }

        const remaining: number = preview.expiresAt - Date.now();

        if (remaining <= 0) {
            const storage: ModeStorage | undefined = storageOrUndefined();

            if (storage !== undefined) {
                clearPreviewRecord(storage);
            }

            // eslint-disable-next-line react-hooks/set-state-in-effect -- An expired preview is removed at once.
            setPreview(undefined);

            return;
        }

        const timer = setTimeout(() => {
            const storage: ModeStorage | undefined = storageOrUndefined();

            if (storage !== undefined) {
                clearPreviewRecord(storage);
            }

            setPreview(undefined);
        }, Math.min(remaining, 2_147_483_647));

        return () => clearTimeout(timer);
    }, [preview]);

    const startPreview = useCallback((theme: AppearanceTheme): void => {
        const storage: ModeStorage | undefined = storageOrUndefined();

        if (storage === undefined) {
            return;
        }

        try {
            setPreview(writePreviewRecord(storage, theme, Date.now()));
        } catch {
            // A blocked or full storage leaves the gallery usable without a browser preview.
        }
    }, []);

    const endPreview = useCallback((): void => {
        const storage: ModeStorage | undefined = storageOrUndefined();

        if (storage !== undefined) {
            clearPreviewRecord(storage);
        }

        setPreview(undefined);
    }, []);

    const startDraft = useCallback((theme: AppearanceTheme): void => {
        setDraft(theme);
    }, []);

    const endDraft = useCallback((): void => {
        setDraft(undefined);
    }, []);

    const value = useMemo<ThemePreviewValue>(() => ({
        safeMode, paintReady, preview, draft, startPreview, endPreview, startDraft, endDraft,
    }), [safeMode, paintReady, preview, draft, startPreview, endPreview, startDraft, endDraft]);

    return <PreviewContext value={value}>{children}</PreviewContext>;
}

/** Withholds the first meaningful paint until the theme is applied or the short wait has passed. */
export function ThemeGate({children}: {readonly children: ReactNode}): ReactElement | null {
    return useThemePreview().paintReady ? <>{children}</> : null;
}

export function useThemePreview(): ThemePreviewValue {
    const value: ThemePreviewValue | undefined = use(PreviewContext);

    if (value === undefined) {
        throw new Error("useThemePreview requires ThemeProvider");
    }

    return value;
}

export function useSafeMode(): boolean {
    return useThemePreview().safeMode;
}
