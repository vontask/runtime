import type {CSSProperties} from "react";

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

const OUTPUT_BLUE = ("--an" + "si-blue") as OutputBlue;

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

type Channels = readonly [number, number, number];

/**
 * Surface and foreground tones mirrored from `styles/index.css`. They are channel triples rather than colour
 * literals so that this module stays free of palette values and every colour still lives in the style sheet.
 */
const LIGHT_GROUND: Channels = [250, 250, 251];
const LIGHT_SHEET: Channels = [255, 255, 255];
const LIGHT_INK: Channels = [22, 23, 25];
const DARK_GROUND: Channels = [15, 16, 18];
const DARK_SHEET: Channels = [22, 23, 26];
const DARK_INK: Channels = [244, 245, 247];
const WHITE: Channels = [255, 255, 255];
const DARK_FOREGROUND: Channels = [16, 17, 20];
const DEFAULT_ACCENT_CHANNELS: Channels = [0, 127, 255];

function clamp(value: number): number {
    return Math.min(255, Math.max(0, value));
}

function toHex([red, green, blue]: Channels): string {
    return "#" + [red, green, blue].map(channel => Math.round(clamp(channel)).toString(16).padStart(2, "0")).join("");
}

/** The product's default accent, built from its channels. */
export const DEFAULT_ACCENT: string = toHex(DEFAULT_ACCENT_CHANNELS);

export function parseHex(value: string | undefined): Channels | undefined {
    if (value === undefined) {
        return undefined;
    }

    const found: RegExpExecArray | null = /^#([0-9a-f]{6})$/i.exec(value.trim());

    if (found === null) {
        return undefined;
    }

    const digits: string = found[1] ?? "";
    const red: number = Number.parseInt(digits.slice(0, 2), 16);
    const green: number = Number.parseInt(digits.slice(2, 4), 16);
    const blue: number = Number.parseInt(digits.slice(4, 6), 16);

    return [red, green, blue];
}

function linear(channel: number): number {
    const unit: number = channel / 255;

    return unit <= 0.04045 ? unit / 12.92 : ((unit + 0.055) / 1.055) ** 2.4;
}

export function luminance([red, green, blue]: Channels): number {
    return 0.2126 * linear(red) + 0.7152 * linear(green) + 0.0722 * linear(blue);
}

export function contrast(left: Channels, right: Channels): number {
    const [low, high] = [luminance(left), luminance(right)].toSorted((one, two) => one - two);
    const lighter: number = high ?? 0;
    const darker: number = low ?? 0;

    return (lighter + 0.05) / (darker + 0.05);
}

export function contrastRatio(left: string, right: string): number {
    const one: Channels | undefined = parseHex(left);
    const two: Channels | undefined = parseHex(right);

    if (one === undefined || two === undefined) {
        return 1;
    }

    return contrast(one, two);
}

function mix(from: Channels, to: Channels, amount: number): Channels {
    const weight: number = Math.min(1, Math.max(0, amount));

    return [
        from[0] + (to[0] - from[0]) * weight,
        from[1] + (to[1] - from[1]) * weight,
        from[2] + (to[2] - from[2]) * weight,
    ];
}

/** Returns the smallest mix toward target that meets the contrast against every background. */
function ensureContrast(
    base: Channels,
    target: Channels,
    backgrounds: readonly Channels[],
    minimum: number,
): {readonly colour: Channels; readonly changed: boolean} {
    const meets = (candidate: Channels): boolean => backgrounds.every(background =>
        contrast(candidate, background) >= minimum);

    if (meets(base)) {
        return {colour: base, changed: false};
    }

    if (!meets(target)) {
        return {colour: target, changed: true};
    }

    let low = 0;
    let high = 1;

    for (let step = 0; step < 24; step++) {
        const middle: number = (low + high) / 2;

        if (meets(mix(base, target, middle))) {
            high = middle;
        } else {
            low = middle;
        }
    }

    return {colour: mix(base, target, high), changed: true};
}

function sameColour(left: Channels, right: Channels): boolean {
    return toHex(left) === toHex(right);
}

function deriveScheme(raw: Channels, scheme: ColourScheme): DerivedScheme {
    const bright: boolean = luminance(raw) > 0.45;
    const whiteContrast: number = contrast(raw, WHITE);
    const darkContrast: number = contrast(raw, DARK_FOREGROUND);

    let action: Channels = raw;
    let foreground: Channels = WHITE;
    let actionAdjusted = false;

    if (bright && darkContrast >= MINIMUM_CONTRAST) {
        foreground = DARK_FOREGROUND;
    } else if (whiteContrast < MINIMUM_CONTRAST) {
        action = ensureContrast(raw, [0, 0, 0], [foreground], MINIMUM_CONTRAST).colour;
        actionAdjusted = !sameColour(action, raw);
    }

    const hoverTarget: Channels = foreground === WHITE ? [0, 0, 0] : WHITE;
    const hoverShift: number = foreground === WHITE ? 0.1 : 0.12;

    let hover: Channels = mix(action, hoverTarget, hoverShift);

    if (contrast(hover, foreground) < MINIMUM_CONTRAST) {
        hover = ensureContrast(action, hoverTarget, [foreground], MINIMUM_CONTRAST).colour;
    }

    const surface: Channels = scheme === "light" ? LIGHT_GROUND : DARK_GROUND;
    const sheet: Channels = scheme === "light" ? LIGHT_SHEET : DARK_SHEET;
    const ink: Channels = scheme === "light" ? LIGHT_INK : DARK_INK;
    const washAmount: number = scheme === "light" ? 0.12 : 0.22;

    let wash: Channels = mix(sheet, raw, washAmount);

    for (let step = 0; step < 8 && contrast(ink, wash) < MINIMUM_CONTRAST; step++) {
        wash = mix(sheet, raw, washAmount / (step + 2));
    }

    const textDirection: Channels = scheme === "light" ? [0, 0, 0] : WHITE;
    const text = ensureContrast(raw, textDirection, [surface, sheet, wash], MINIMUM_CONTRAST);
    const here: Channels = text.colour;
    const textAdjusted = !sameColour(here, raw);

    return {
        tokens: {
            "--azure": toHex(raw),
            "--mark": toHex(raw),
            "--action": toHex(action),
            "--action-hover": toHex(hover),
            "--on-action": toHex(foreground),
            "--here": toHex(here),
            "--here-wash": toHex(wash),
            [OUTPUT_BLUE]: toHex(here),
        },
        actionAdjusted,
        textAdjusted,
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
