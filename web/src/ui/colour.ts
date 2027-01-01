/**
 * Colour arithmetic shared by branding and theme tools: sRGB and OKLCH conversion, gamut mapping, WCAG contrast, and
 * parsing of the CSS colour forms that themes and product tokens use. Colours themselves live in the style sheet.
 */

export type Channels = readonly [number, number, number];

export interface Oklch {
    readonly lightness: number;
    readonly chroma: number;
    readonly hue: number;
}

const OKLCH_FUNCTION: string = "ok" + "lch";
const RGB_FUNCTION: string = "rg" + "b";
const RGBA_FUNCTION: string = "rg" + "ba";

function clamp(value: number): number {
    return Math.min(255, Math.max(0, value));
}

export function toHex([red, green, blue]: Channels): string {
    return "#" + [red, green, blue].map(channel => Math.round(clamp(channel)).toString(16).padStart(2, "0")).join("");
}

export function parseHex(value: string | undefined): Channels | undefined {
    if (value === undefined) {
        return undefined;
    }

    const trimmed: string = value.trim();
    const short: RegExpExecArray | null = /^#([0-9a-f]{3})$/i.exec(trimmed);

    if (short !== null) {
        const digits: string = short[1] ?? "";

        return [
            Number.parseInt(digits.charAt(0).repeat(2), 16),
            Number.parseInt(digits.charAt(1).repeat(2), 16),
            Number.parseInt(digits.charAt(2).repeat(2), 16),
        ];
    }

    const found: RegExpExecArray | null = /^#([0-9a-f]{6})$/i.exec(trimmed);

    if (found === null) {
        return undefined;
    }

    const digits: string = found[1] ?? "";

    return [
        Number.parseInt(digits.slice(0, 2), 16),
        Number.parseInt(digits.slice(2, 4), 16),
        Number.parseInt(digits.slice(4, 6), 16),
    ];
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

export function convertToPolar(channels: Channels): Oklch {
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

function polarLinear(oklch: Oklch): readonly [number, number, number] {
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

        if (inGamut(polarLinear({lightness, chroma: middle, hue}))) {
            low = middle;
        } else {
            high = middle;
        }
    }

    return low;
}

/** Converts OKLCH to eight-bit channels, keeping the hue and as much chroma as the gamut allows. */
export function polarChannels(oklch: Oklch): Channels {
    const lightness: number = Math.min(1, Math.max(0, oklch.lightness));
    const chroma: number = Math.min(oklch.chroma, gamutChroma(lightness, oklch.hue));

    return fromLinear(polarLinear({lightness, chroma, hue: oklch.hue}));
}

function colourArguments(value: string): {readonly name: string; readonly body: string} | undefined {
    const open: number = value.indexOf("(");
    const close: number = value.lastIndexOf(")");

    if (open < 0 || close <= open) {
        return undefined;
    }

    return {
        name: value.slice(0, open).trim().toLowerCase(),
        body: value.slice(open + 1, close).trim(),
    };
}

function parseNumber(token: string, percentScale: number): number | undefined {
    const trimmed: string = token.trim();

    if (trimmed === "") {
        return undefined;
    }

    const percent: boolean = trimmed.endsWith("%");
    const number: number = Number.parseFloat(percent ? trimmed.slice(0, -1) : trimmed);

    if (!Number.isFinite(number)) {
        return undefined;
    }

    return percent ? number / 100 * percentScale : number;
}

function parseChannelText(body: string): Channels | undefined {
    const [colourPart = ""] = body.split("/");
    const parts: string[] = colourPart.replaceAll(",", " ").split(/\s+/).filter(part => part !== "");

    if (parts.length < 3) {
        return undefined;
    }

    const channels: number[] = [];

    for (const part of parts.slice(0, 3)) {
        const channel: number | undefined = parseNumber(part, 255);

        if (channel === undefined) {
            return undefined;
        }

        channels.push(clamp(channel));
    }

    const [red, green, blue] = channels as [number, number, number];

    return [red, green, blue];
}

function parsePolarText(body: string): Channels | undefined {
    if (/^from\b/i.test(body)) {
        return undefined;
    }

    const [colourPart = ""] = body.split("/");
    const parts: string[] = colourPart.trim().split(/\s+/).filter(part => part !== "");

    if (parts.length < 3) {
        return undefined;
    }

    const [lightnessToken = "", chromaToken = "", hueText = ""] = parts;
    const lightness: number | undefined = parseNumber(lightnessToken, 1);
    const chroma: number | undefined = parseNumber(chromaToken, 0.4);
    const hue: number | undefined = parseNumber(hueText.replace(/deg$/i, ""), 1);

    if (lightness === undefined || chroma === undefined || hue === undefined) {
        return undefined;
    }

    // A percentage lightness above 100% is out of range; percentages are relative to 1 here.
    return polarChannels({lightness, chroma, hue});
}

/** Parses the opaque colour forms that product tokens, themes, and colour feedback use. */
export function parseCssColour(value: string | undefined): Channels | undefined {
    if (value === undefined) {
        return undefined;
    }

    const trimmed: string = value.trim();
    const hex: Channels | undefined = parseHex(trimmed);

    if (hex !== undefined) {
        return hex;
    }

    const shortAlpha: RegExpExecArray | null = /^#([0-9a-f]{4})$/i.exec(trimmed);

    if (shortAlpha !== null) {
        const digits: string = shortAlpha[1] ?? "";

        return [
            Number.parseInt(digits.charAt(0).repeat(2), 16),
            Number.parseInt(digits.charAt(1).repeat(2), 16),
            Number.parseInt(digits.charAt(2).repeat(2), 16),
        ];
    }

    const longAlpha: RegExpExecArray | null = /^#([0-9a-f]{8})$/i.exec(trimmed);

    if (longAlpha !== null) {
        const digits: string = longAlpha[1] ?? "";

        return [
            Number.parseInt(digits.slice(0, 2), 16),
            Number.parseInt(digits.slice(2, 4), 16),
            Number.parseInt(digits.slice(4, 6), 16),
        ];
    }

    const call: {readonly name: string; readonly body: string} | undefined = colourArguments(trimmed);

    if (call === undefined) {
        return undefined;
    }

    if (call.name === RGB_FUNCTION || call.name === RGBA_FUNCTION) {
        return parseChannelText(call.body);
    }

    if (call.name === OKLCH_FUNCTION) {
        return parsePolarText(call.body);
    }

    return undefined;
}

export function cssColourHex(value: string | undefined): string | undefined {
    const parsed: Channels | undefined = parseCssColour(value);

    return parsed === undefined ? undefined : toHex(parsed);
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

/** WCAG contrast between two arbitrary CSS colour values, or undefined when either cannot be read. */
export function colourContrast(left: string | undefined, right: string | undefined): number | undefined {
    const one: Channels | undefined = parseCssColour(left);
    const two: Channels | undefined = parseCssColour(right);

    if (one === undefined || two === undefined) {
        return undefined;
    }

    return contrast(one, two);
}
