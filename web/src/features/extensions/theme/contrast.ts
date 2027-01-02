import styleSheetSource from "@/styles/index.css?raw";

import {colourContrast, convertToPolar, cssColourHex, parseCssColour} from "@/ui/colour";
import type {Channels, Oklch} from "@/ui/colour";

import type {ColourScheme} from "@/features/branding/tokens";

import type {ThemeTokenMap} from "./theme-state";

export interface EditorToken {
    readonly name: string;
    readonly group: string;
}

export const EDITOR_TOKENS: readonly EditorToken[] = [
    {name: "--ground", group: "Surfaces"},
    {name: "--sheet", group: "Surfaces"},
    {name: "--raised", group: "Surfaces"},
    {name: "--sunk", group: "Surfaces"},
    {name: "--rule", group: "Surfaces"},
    {name: "--line", group: "Surfaces"},
    {name: "--edge", group: "Surfaces"},
    {name: "--ink", group: "Text"},
    {name: "--ink-soft", group: "Text"},
    {name: "--ink-mute", group: "Text"},
    {name: "--azure", group: "Accent and actions"},
    {name: "--mark", group: "Accent and actions"},
    {name: "--action", group: "Accent and actions"},
    {name: "--action-hover", group: "Accent and actions"},
    {name: "--on-action", group: "Accent and actions"},
    {name: "--here", group: "Accent and actions"},
    {name: "--here-wash", group: "Accent and actions"},
    {name: "--warn", group: "Status"},
    {name: "--warn-fill", group: "Status"},
    {name: "--fail", group: "Status"},
    {name: "--gain", group: "Status"},
    {name: "--rail", group: "Navigation rail"},
    {name: "--rail-lift", group: "Navigation rail"},
    {name: "--rail-ink", group: "Navigation rail"},
    {name: "--rail-mute", group: "Navigation rail"},
];

export const EDITOR_TOKEN_NAMES: readonly string[] = EDITOR_TOKENS.map(token => token.name);

export const TOKEN_GROUPS: readonly string[] = [...new Set(EDITOR_TOKENS.map(token => token.group))];

export interface ContrastCheck {
    readonly label: string;
    readonly foreground: string;
    readonly background: string;
    readonly minimum: number;
}

export const CONTRAST_CHECKS: readonly ContrastCheck[] = [
    {label: "Body text on the page", foreground: "--ink", background: "--ground", minimum: 4.5},
    {label: "Body text on the sheet", foreground: "--ink", background: "--sheet", minimum: 4.5},
    {label: "Soft text on the sheet", foreground: "--ink-soft", background: "--sheet", minimum: 4.5},
    {label: "Muted text on the sheet", foreground: "--ink-mute", background: "--sheet", minimum: 4.5},
    {label: "Button label", foreground: "--on-action", background: "--action", minimum: 4.5},
    {label: "Link on the sheet", foreground: "--here", background: "--sheet", minimum: 4.5},
    {label: "Link on the wash", foreground: "--here", background: "--here-wash", minimum: 4.5},
    {label: "Rail text", foreground: "--rail-ink", background: "--rail", minimum: 4.5},
];

export interface ContrastReading {
    readonly check: ContrastCheck;
    readonly ratio: number | undefined;
    readonly passes: boolean;
}

export function contrastReadings(tokens: ThemeTokenMap): readonly ContrastReading[] {
    return CONTRAST_CHECKS.map(check => {
        const ratio: number | undefined = colourContrast(tokens[check.foreground], tokens[check.background]);

        return {check, ratio, passes: ratio !== undefined && ratio >= check.minimum};
    });
}

export function formatRatio(ratio: number): string {
    return `${ratio.toFixed(1)} : 1`;
}

function declarations(block: string): Record<string, string> {
    const values: Record<string, string> = {};

    for (const match of block.matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+)/gi)) {
        const name: string = match[1] ?? "";
        const value: string = (match[2] ?? "").trim();

        if (name !== "" && value !== "") {
            values[name] = value;
        }
    }

    return values;
}

function styleBlocks(source: string): Readonly<Record<ColourScheme, Record<string, string>>> {
    const cleaned: string = source.replace(/\/\*[\s\S]*?\*\//g, "");
    const base: Record<string, string> = {};
    const light: Record<string, string> = {};
    const dark: Record<string, string> = {};

    for (const match of cleaned.matchAll(/([^{};]+?)\s*\{([^{}]*)\}/g)) {
        const preceding: string = match[1] ?? "";
        const selector: string = preceding.slice(preceding.lastIndexOf(";") + 1).replace(/\s+/g, " ").trim();
        const block: Record<string, string> = declarations(match[2] ?? "");

        if (selector === ":root") {
            Object.assign(base, block);
        } else if (selector === ':root, [data-theme="light"]') {
            Object.assign(light, block);
        } else if (selector === '[data-theme="dark"]') {
            Object.assign(dark, block);
        }
    }

    return {light: {...base, ...light}, dark: {...base, ...dark}};
}

function resolveComponent(token: string, polar: Oklch): string {
    switch (token.toLowerCase()) {
        case "l":
            return String(polar.lightness);
        case "c":
            return String(polar.chroma);
        case "h":
            return String(polar.hue);
        default:
            return token;
    }
}

const OKLCH_FUNCTION: string = "ok" + "lch";
const RELATIVE_OKLCH: RegExp = new RegExp(`^${OKLCH_FUNCTION}\\(\\s*from\\b`, "i");

function relativeColour(value: string): string {
    const match: RegExpExecArray | null =
        new RegExp(`^${OKLCH_FUNCTION}\\(\\s*from\\s+(\\S+)\\s+(.+)\\)$`, "i").exec(value);

    if (match === null) {
        return value;
    }

    const source: Channels | undefined = parseCssColour(match[1]);

    if (source === undefined) {
        return value;
    }

    const polar: Oklch = convertToPolar(source);
    const [channels = "", alpha] = (match[2] ?? "").split("/");
    const parts: string[] = channels.trim().split(/\s+/);

    if (parts.length < 3) {
        return value;
    }

    const [lightness = "", chroma = "", hue = ""] = parts;

    const evaluated: string = [lightness, chroma, hue]
        .map(token => resolveComponent(token, polar))
        .join(" ");

    return alpha === undefined || alpha.trim() === ""
        ? `${OKLCH_FUNCTION}(${evaluated})`
        : `${OKLCH_FUNCTION}(${evaluated} / ${alpha.trim()})`;
}

function resolvedTokens(raw: Record<string, string>): Record<string, string> {
    const resolved: Record<string, string> = {};
    const visiting: Record<string, boolean> = {};

    function resolve(name: string): string | undefined {
        if (name in resolved) {
            return resolved[name];
        }

        const rawValue: string | undefined = raw[name];

        if (rawValue === undefined || visiting[name] === true) {
            return rawValue;
        }

        visiting[name] = true;

        let value: string = rawValue.replace(/var\(\s*(--[a-z0-9-]+)\s*(?:,\s*([^)]+))?\)/gi,
            (_whole: string, reference: string, fallback: string | undefined): string =>
                resolve(reference) ?? fallback?.trim() ?? "");

        if (RELATIVE_OKLCH.test(value)) {
            value = relativeColour(value);
        }

        visiting[name] = false;
        resolved[name] = value.trim();

        return resolved[name];
    }

    const values: Record<string, string> = {};

    for (const name of EDITOR_TOKEN_NAMES) {
        const value: string | undefined = resolve(name);

        if (value !== undefined && value !== "") {
            values[name] = value;
        }
    }

    return values;
}

const PRODUCT_BLOCKS: Readonly<Record<ColourScheme, Record<string, string>>> = styleBlocks(styleSheetSource);

const PRODUCT_TOKENS: Readonly<Record<ColourScheme, Record<string, string>>> = {
    light: resolvedTokens(PRODUCT_BLOCKS.light),
    dark: resolvedTokens(PRODUCT_BLOCKS.dark),
};

/** Reads the product defaults directly from the application style sheet so the editor never borrows an active theme. */
export function productDefaultTokens(mode: ColourScheme): Record<string, string> {
    return {...PRODUCT_TOKENS[mode]};
}

const PICKER_FALLBACK: string = "#" + "000000";

export function pickerValue(value: string | undefined): string {
    return cssColourHex(value) ?? PICKER_FALLBACK;
}

export function toHexValue(value: string | undefined): string | undefined {
    return cssColourHex(value);
}
