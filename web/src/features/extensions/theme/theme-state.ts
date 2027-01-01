import type {ModeStorage} from "../safe-mode";

export type ThemeTokenMap = Readonly<Record<string, string>>;

/** The parts of an installed theme that the dashboard needs to draw it. */
export interface AppearanceTheme {
    readonly versionId?: string;
    readonly packageId?: string;
    readonly version?: string;
    readonly name?: string;
    readonly digest?: string;
    readonly light: ThemeTokenMap;
    readonly dark: ThemeTokenMap;
    readonly css?: string | undefined;
    readonly cssUrl?: string | undefined;
}

export const PREVIEW_KEY = "runtime.theme-preview";
export const PREVIEW_LIMIT_MS = 30 * 60 * 1000;

export interface PreviewRecord {
    readonly theme: AppearanceTheme;
    readonly startedAt: number;
    readonly expiresAt: number;
}

const TOKEN_NAME = /^--[a-z0-9-]+$/i;
const UNSAFE_VALUE = /[;{}<>\n\r]/;

function tokenDeclarations(tokens: ThemeTokenMap): string {
    const declarations: string[] = [];

    for (const [name, raw] of Object.entries(tokens)) {
        const value: string = raw.trim();

        if (!TOKEN_NAME.test(name) || value === "" || value.length > 1024 || UNSAFE_VALUE.test(value)) {
            continue;
        }

        declarations.push(`${name}: ${value}`);
    }

    return declarations.join("; ");
}

/**
 * Token overrides are placed in a style sheet rather than inline, so a configured branding accent, which is set as an
 * inline custom property on the root, still outranks the theme, and the theme outranks product defaults.
 */
export function themeTokenCss(theme: AppearanceTheme | undefined): string {
    if (theme === undefined) {
        return "";
    }

    const light: string = tokenDeclarations(theme.light);
    const dark: string = tokenDeclarations(theme.dark);
    const rules: string[] = [];

    if (light !== "") {
        rules.push(`:root[data-theme="light"] { ${light} }`);
    }

    if (dark !== "") {
        rules.push(`:root[data-theme="dark"] { ${dark} }`);
    }

    return rules.join("\n");
}

export function themeKey(theme: AppearanceTheme | undefined): string {
    if (theme === undefined) {
        return "";
    }

    return [theme.versionId ?? "", theme.digest ?? "", theme.cssUrl ?? "", theme.css ?? "", JSON.stringify(theme.light)]
        .join("|");
}

function isTokenMap(value: unknown): value is ThemeTokenMap {
    if (typeof value !== "object" || value === null || Array.isArray(value)) {
        return false;
    }

    return Object.values(value).every(entry => typeof entry === "string");
}

function readTheme(value: unknown): AppearanceTheme | undefined {
    if (typeof value !== "object" || value === null) {
        return undefined;
    }

    const record = value as Record<string, unknown>;

    if (!isTokenMap(record["light"]) || !isTokenMap(record["dark"])) {
        return undefined;
    }

    const text = (key: string): string | undefined =>
        typeof record[key] === "string" ? record[key] : undefined;

    return {
        ...(text("versionId") === undefined ? {} : {versionId: text("versionId")}),
        ...(text("packageId") === undefined ? {} : {packageId: text("packageId")}),
        ...(text("version") === undefined ? {} : {version: text("version")}),
        ...(text("name") === undefined ? {} : {name: text("name")}),
        ...(text("digest") === undefined ? {} : {digest: text("digest")}),
        light: record["light"],
        dark: record["dark"],
        ...(text("css") === undefined ? {} : {css: text("css")}),
        ...(text("cssUrl") === undefined ? {} : {cssUrl: text("cssUrl")}),
    };
}

/** Reads a browser-local preview. An expired or malformed record is removed rather than used. */
export function readPreviewRecord(storage: ModeStorage, now: number): PreviewRecord | undefined {
    let raw: string | null;

    try {
        raw = storage.getItem(PREVIEW_KEY);
    } catch {
        return undefined;
    }

    if (raw === null) {
        return undefined;
    }

    let parsed: unknown;

    try {
        parsed = JSON.parse(raw);
    } catch {
        storage.removeItem(PREVIEW_KEY);

        return undefined;
    }

    if (typeof parsed !== "object" || parsed === null) {
        storage.removeItem(PREVIEW_KEY);

        return undefined;
    }

    const record = parsed as Record<string, unknown>;
    const theme: AppearanceTheme | undefined = readTheme(record["theme"]);
    const startedAt: unknown = record["startedAt"];
    const expiresAt: unknown = record["expiresAt"];

    if (theme === undefined || typeof startedAt !== "number" || typeof expiresAt !== "number"
        || !Number.isFinite(startedAt) || !Number.isFinite(expiresAt)
        || expiresAt <= now || expiresAt - now > PREVIEW_LIMIT_MS || startedAt > expiresAt) {
        storage.removeItem(PREVIEW_KEY);

        return undefined;
    }

    return {theme, startedAt, expiresAt};
}

/** Starts a preview that ends by itself after at most thirty minutes. */
export function writePreviewRecord(storage: ModeStorage, theme: AppearanceTheme, now: number): PreviewRecord {
    const record: PreviewRecord = {
        theme: {
            ...(theme.versionId === undefined ? {} : {versionId: theme.versionId}),
            ...(theme.packageId === undefined ? {} : {packageId: theme.packageId}),
            ...(theme.version === undefined ? {} : {version: theme.version}),
            ...(theme.name === undefined ? {} : {name: theme.name}),
            ...(theme.digest === undefined ? {} : {digest: theme.digest}),
            light: {...theme.light},
            dark: {...theme.dark},
            ...(theme.css === undefined ? {} : {css: theme.css}),
            ...(theme.cssUrl === undefined ? {} : {cssUrl: theme.cssUrl}),
        },
        startedAt: now,
        expiresAt: now + PREVIEW_LIMIT_MS,
    };

    storage.setItem(PREVIEW_KEY, JSON.stringify(record));

    return record;
}

export function clearPreviewRecord(storage: ModeStorage): void {
    try {
        storage.removeItem(PREVIEW_KEY);
    } catch {
        // A blocked storage has nothing to clear.
    }
}

export function previewRemaining(record: PreviewRecord, now: number): number {
    return Math.max(0, record.expiresAt - now);
}
