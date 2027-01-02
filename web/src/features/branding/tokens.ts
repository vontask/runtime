import type {CSSProperties} from "react";

import {
    contrast,
    contrastRatio,
    convertToPolar,
    luminance,
    parseHex,
    polarChannels,
    toHex,
    type Channels,
    type Oklch,
} from "@/ui/colour";

export {contrast, contrastRatio, luminance, parseHex};
export type {Channels, Oklch};

export type ColourScheme = "light" | "dark";

type OutputBlue = `--an${"si-blue"}`;

export type TokenName =
    | "--azure"
    | "--mark"
    | "--action"
    | "--action-hover"
    | "--on-action"
    | "--here"
    | "--here-wash"
    | OutputBlue;

export type TokenSet = Readonly<Record<TokenName, string>>;

export interface DerivedScheme {
    readonly tokens: TokenSet;
    /** Whether the chosen colour was changed for button backgrounds to keep their text readable. */
    readonly actionAdjusted: boolean;
    /** Whether links and highlights use a different tone from the chosen colour for readable contrast. */
    readonly textAdjusted: boolean;
}

export interface BrandingTokens {
    readonly light: DerivedScheme | undefined;
    readonly dark: DerivedScheme | undefined;
}

const OUTPUT_BLUE = ("--an" + "si-blue") as OutputBlue;

const TOKEN_NAMES: readonly TokenName[] = [
    "--azure",
    "--mark",
    "--action",
    "--action-hover",
    "--on-action",
    "--here",
    "--here-wash",
    OUTPUT_BLUE,
];

// A little above 4.5 leaves room for rounding each channel to eight bits without dropping below AA.
const MINIMUM_CONTRAST = 4.6;

/**
 * Surface and foreground tones mirrored from `styles/index.css`. They are channel triples rather than colour
 * literals so that this module stays free of palette values and every colour still lives in the style sheet.
 */
const LIGHT_GROUND: Channels = [247, 247, 247];
const LIGHT_SHEET: Channels = [255, 255, 255];
const LIGHT_INK: Channels = [22, 23, 25];
const DARK_GROUND: Channels = [5, 5, 6];
const DARK_SHEET: Channels = [8, 8, 9];
const DARK_INK: Channels = [244, 245, 247];
const DARK_RAISED: Channels = [17, 18, 19];
const WHITE: Channels = [255, 255, 255];
const DARK_FOREGROUND: Channels = [7, 7, 7];
const DEFAULT_ACCENT_CHANNELS: Channels = [0, 127, 255];

const LIGHT_SHEET_POLAR: Oklch = convertToPolar(LIGHT_SHEET);
const DARK_SHEET_POLAR: Oklch = convertToPolar(DARK_SHEET);

/** The product's default accent, built from its channels. */
export const DEFAULT_ACCENT: string = toHex(DEFAULT_ACCENT_CHANNELS);

function polarHex(oklch: Oklch): string {
    return toHex(polarChannels(oklch));
}

function mixPolar(from: Oklch, to: Oklch, amount: number): Oklch {
    const weight: number = Math.min(1, Math.max(0, amount));
    const difference: number = ((to.hue - from.hue + 540) % 360) - 180;
    const hue: number = from.hue + difference * weight;

    return {
        lightness: from.lightness + (to.lightness - from.lightness) * weight,
        chroma: from.chroma + (to.chroma - from.chroma) * weight,
        hue: hue < 0 ? hue + 360 : hue % 360,
    };
}

function passes(base: Oklch, backgrounds: readonly Channels[], minimum: number): boolean {
    const candidate: Channels = polarChannels(base);

    return backgrounds.every(background => contrast(candidate, background) >= minimum);
}

/**
 * Moves lightness toward black or white while keeping the hue and as much chroma as the gamut allows, until the
 * colour has the required contrast against every background. The smallest move that passes is chosen.
 */
function pushContrast(
    base: Oklch,
    direction: "dark" | "light",
    backgrounds: readonly Channels[],
    minimum: number,
): {readonly colour: Oklch; readonly changed: boolean} {
    if (passes(base, backgrounds, minimum)) {
        return {colour: base, changed: false};
    }

    const limit: number = direction === "dark" ? 0 : 1;

    let low = 0;
    let high = 1;

    for (let step = 0; step < 24; step++) {
        const middle: number = (low + high) / 2;

        const candidate: Oklch = {
            ...base,
            lightness: base.lightness + (limit - base.lightness) * middle,
        };

        if (passes(candidate, backgrounds, minimum)) {
            high = middle;
        } else {
            low = middle;
        }
    }

    return {
        colour: {...base, lightness: base.lightness + (limit - base.lightness) * high},
        changed: true,
    };
}

function sameColour(left: string, right: string): boolean {
    return left.toLowerCase() === right.toLowerCase();
}

function deriveScheme(raw: Channels, scheme: ColourScheme): DerivedScheme {
    const rawOklch: Oklch = convertToPolar(raw);
    const rawHex: string = toHex(raw);

    let foreground: Channels = WHITE;

    // White is kept where it is readable. A brighter colour, like azure itself, stays as chosen under a dark label.
    if (contrast(raw, WHITE) < MINIMUM_CONTRAST && contrast(raw, DARK_FOREGROUND) >= MINIMUM_CONTRAST) {
        foreground = DARK_FOREGROUND;
    }

    let action: Oklch = rawOklch;
    let actionAdjusted = false;

    if (foreground === WHITE && contrast(raw, WHITE) < MINIMUM_CONTRAST) {
        const pushed = pushContrast(rawOklch, "dark", [WHITE], MINIMUM_CONTRAST);

        action = pushed.colour;
        actionAdjusted = pushed.changed;
    }

    const hoverDirection: "dark" | "light" = foreground === WHITE ? "dark" : "light";
    const hoverShift: number = hoverDirection === "dark" ? -0.06 : 0.05;

    const hoverStart: Oklch = {
        ...action,
        lightness: Math.min(1, Math.max(0, action.lightness + hoverShift)),
    };

    const hover: Oklch = pushContrast(hoverStart, hoverDirection, [foreground], MINIMUM_CONTRAST).colour;

    const sheetOklch: Oklch = scheme === "light" ? LIGHT_SHEET_POLAR : DARK_SHEET_POLAR;
    const surface: Channels = scheme === "light" ? LIGHT_GROUND : DARK_GROUND;
    const sheet: Channels = scheme === "light" ? LIGHT_SHEET : DARK_SHEET;
    const ink: Channels = scheme === "light" ? LIGHT_INK : DARK_INK;
    const washAmount: number = scheme === "light" ? 0.1 : 0.14;

    let wash: Oklch = mixPolar(sheetOklch, rawOklch, washAmount);

    for (let step = 0; step < 8 && contrast(ink, polarChannels(wash)) < MINIMUM_CONTRAST; step++) {
        wash = mixPolar(sheetOklch, rawOklch, washAmount / (step + 2));
    }

    const washChannels: Channels = polarChannels(wash);
    const textDirection: "dark" | "light" = scheme === "light" ? "dark" : "light";

    const here: Oklch = pushContrast(
        rawOklch,
        textDirection,
        [surface, sheet, washChannels, ...(scheme === "dark" ? [DARK_RAISED] : [])],
        MINIMUM_CONTRAST,
    ).colour;

    const actionHex: string = polarHex(action);
    const hereHex: string = polarHex(here);

    return {
        tokens: {
            "--azure": rawHex,
            "--mark": rawHex,
            "--action": actionHex,
            "--action-hover": polarHex(hover),
            "--on-action": toHex(foreground),
            "--here": hereHex,
            "--here-wash": toHex(washChannels),
            [OUTPUT_BLUE]: hereHex,
        },
        actionAdjusted,
        textAdjusted: !sameColour(hereHex, rawHex),
    };
}

/** Derives the accent tokens of each theme from the chosen colours. An absent or invalid colour keeps CSS defaults. */
export function deriveBrandingTokens(accentLight?: string, accentDark?: string): BrandingTokens {
    const light: Channels | undefined = parseHex(accentLight);
    const dark: Channels | undefined = parseHex(accentDark);

    return {
        light: light === undefined ? undefined : deriveScheme(light, "light"),
        dark: dark === undefined ? undefined : deriveScheme(dark, "dark"),
    };
}

/** Says in plain words why a chosen colour does not appear exactly as chosen. */
export function adjustmentNote(scheme: ColourScheme, derived: DerivedScheme | undefined): string | undefined {
    if (derived === undefined) {
        return undefined;
    }

    const clauses: string[] = [];

    if (derived.actionAdjusted) {
        clauses.push(`buttons use ${derived.tokens["--action"]} so their text keeps a 4.5:1 contrast`);
    }

    if (derived.textAdjusted) {
        clauses.push(`links and highlights use ${derived.tokens["--here"]} for readable contrast`);
    }

    if (clauses.length === 0) {
        return undefined;
    }

    return `Adjusted for the ${scheme} theme: ${clauses.join(", and ")}.`;
}

/** Applies one theme's accent tokens to an element, replacing every token this module owns. */
export function applyTokens(element: HTMLElement, tokens: TokenSet | undefined): void {
    for (const name of TOKEN_NAMES) {
        if (tokens === undefined) {
            element.style.removeProperty(name);
        } else {
            element.style.setProperty(name, tokens[name]);
        }
    }
}

/** Applies the accent of the current theme to the document. Branding wins over product defaults and themes. */
export function applyBrandingTokens(
    accentLight: string | undefined,
    accentDark: string | undefined,
    scheme: ColourScheme,
): void {
    const derived: BrandingTokens = deriveBrandingTokens(accentLight, accentDark);

    applyTokens(document.documentElement, derived[scheme]?.tokens);
}

/** Returns inline style for an element that previews a theme, such as a light preview inside a dark page. */
export function tokenStyle(tokens: TokenSet | undefined): CSSProperties {
    if (tokens === undefined) {
        return {};
    }

    const style: Record<string, string> = {};

    for (const name of TOKEN_NAMES) {
        style[name] = tokens[name];
    }

    return style;
}
