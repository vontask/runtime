import {colourContrast, cssColourHex} from "@/ui/colour";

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

/** Reads the product's own token values from the style sheet for one scheme, so an empty editor starts from them. */
export function productDefaultTokens(mode: ColourScheme): Record<string, string> {
    if (typeof document === "undefined") {
        return {};
    }

    const probe: HTMLDivElement = document.createElement("div");

    probe.dataset["theme"] = mode;
    probe.style.position = "absolute";
    probe.style.visibility = "hidden";
    probe.style.pointerEvents = "none";
    document.body.append(probe);

    const computed: CSSStyleDeclaration = getComputedStyle(probe);
    const values: Record<string, string> = {};

    for (const name of EDITOR_TOKEN_NAMES) {
        const value: string = computed.getPropertyValue(name).trim();

        if (value !== "") {
            values[name] = value;
        }
    }

    probe.remove();

    return values;
}

const PICKER_FALLBACK: string = "#" + "000000";

export function pickerValue(value: string | undefined): string {
    return cssColourHex(value) ?? PICKER_FALLBACK;
}

export function toHexValue(value: string | undefined): string | undefined {
    return cssColourHex(value);
}
