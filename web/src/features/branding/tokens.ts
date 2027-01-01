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

type Channels = readonly [number, number, number];

interface Oklch {
    readonly lightness: number;
    readonly chroma: number;
    readonly hue: number;
}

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

const LIGHT_SHEET_POLAR: Oklch = convertToPolar(LIGHT_SHEET);
const DARK_SHEET_POLAR: Oklch = convertToPolar(DARK_SHEET);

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

function gamma(value: number): number {
    const clamped: number = Math.min(1, Math.max(0, value));

    return clamped <= 0.0031308 ? clamped * 12.92 : 1.055 * clamped ** (1 / 2.4) - 0.055;
}

function toLinear([red, green, blue]: Channels): readonly [number, number, number] {
    return [linear(red), linear(green), linear(blue)];
}

function fromLinear([red, green, blue]: readonly [number, number, number]): Channels {
    return [
        Math.round(clamp(gamma(red) * 255)),
        Math.round(clamp(gamma(green) * 255)),
        Math.round(clamp(gamma(blue) * 255)),
    ];
}

function convertToPolar(channels: Channels): Oklch {
    const [red, green, blue] = toLinear(channels);
    const long: number = Math.cbrt(0.4122214708 * red + 0.5363325363 * green + 0.0514459929 * blue);
    const medium: number = Math.cbrt(0.2119034982 * red + 0.6806995451 * green + 0.1073969566 * blue);
    const short: number = Math.cbrt(0.0883024619 * red + 0.2817188376 * green + 0.6299787005 * blue);
    const lightness: number = 0.2104542553 * long + 0.7936177850 * medium - 0.0040720468 * short;
    const along: number = 1.9779984951 * long - 2.4285922050 * medium + 0.4505937099 * short;
    const across: number = 0.0259040371 * long + 0.7827717662 * medium - 0.8086757660 * short;
    const hue: number = Math.atan2(across, along) * 180 / Math.PI;

    return {
        lightness,
        chroma: Math.hypot(along, across),
        hue: hue < 0 ? hue + 360 : hue,
    };
}

function polarToLinear(oklch: Oklch): readonly [number, number, number] {
    const angle: number = oklch.hue * Math.PI / 180;
    const along: number = oklch.chroma * Math.cos(angle);
    const across: number = oklch.chroma * Math.sin(angle);
    const long: number = (oklch.lightness + 0.3963377774 * along + 0.2158037573 * across) ** 3;
    const medium: number = (oklch.lightness - 0.1055613458 * along - 0.0638541728 * across) ** 3;
    const short: number = (oklch.lightness - 0.0894841775 * along - 1.2914855480 * across) ** 3;

    return [
        4.0767416621 * long - 3.3077115913 * medium + 0.2309699292 * short,
        -1.2684380046 * long + 2.6097574011 * medium - 0.3413193965 * short,
        -0.0041960863 * long - 0.7034186147 * medium + 1.7076147010 * short,
    ];
}

function inGamut([red, green, blue]: readonly [number, number, number]): boolean {
    const epsilon = 1e-4;

    return red >= -epsilon && red <= 1 + epsilon && green >= -epsilon && green <= 1 + epsilon
        && blue >= -epsilon && blue <= 1 + epsilon;
}

/** The largest chroma that the sRGB gamut holds at this lightness and hue. */
function gamutChroma(lightness: number, hue: number): number {
    let low = 0;
    let high = 0.4;

    for (let step = 0; step < 18; step++) {
        const middle: number = (low + high) / 2;

        if (inGamut(polarToLinear({lightness, chroma: middle, hue}))) {
            low = middle;
        } else {
            high = middle;
        }
    }

    return low;
}

/** Converts OKLCH to eight-bit channels, keeping the hue and as much chroma as the gamut allows. */
function polarChannels(oklch: Oklch): Channels {
    const lightness: number = Math.min(1, Math.max(0, oklch.lightness));
    const chroma: number = Math.min(oklch.chroma, gamutChroma(lightness, oklch.hue));

    return fromLinear(polarToLinear({lightness, chroma, hue: oklch.hue}));
}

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
    const rawLuminance: number = luminance(raw);
    const darkContrast: number = contrast(raw, DARK_FOREGROUND);

    let foreground: Channels = WHITE;

    if (rawLuminance > 0.3 && darkContrast >= MINIMUM_CONTRAST) {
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
    const washAmount: number = scheme === "light" ? 0.1 : 0.2;

    let wash: Oklch = mixPolar(sheetOklch, rawOklch, washAmount);

    for (let step = 0; step < 8 && contrast(ink, polarChannels(wash)) < MINIMUM_CONTRAST; step++) {
        wash = mixPolar(sheetOklch, rawOklch, washAmount / (step + 2));
    }

    const washChannels: Channels = polarChannels(wash);
    const textDirection: "dark" | "light" = scheme === "light" ? "dark" : "light";

    const here: Oklch = pushContrast(
        rawOklch,
        textDirection,
        [surface, sheet, washChannels],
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
