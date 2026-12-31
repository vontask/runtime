/** A colour that the theme defines for output. Whatever an application asks for becomes the nearest of these. */
export type AnsiColour = "red" | "green" | "yellow" | "blue" | "magenta" | "cyan" | "mute" | "ink";

interface AnsiStyle {
    readonly colour?: AnsiColour | undefined;
    readonly wash?: AnsiColour | undefined;
    readonly bold?: boolean;
    readonly faint?: boolean;
    readonly italic?: boolean;
    readonly underline?: boolean;
    readonly struck?: boolean;
    readonly inverse?: boolean;
}

/** Consecutive characters that look the same. The text is plain and must be inserted as text. */
export interface AnsiSegment extends AnsiStyle {
    readonly text: string;
}

/**
 * Control sequences in the order they have to be tried: complete ones, of which only `m` has a meaning here, unfinished
 * ones, strings such as titles and links, other escapes, and single control characters except a tab.
 */
// eslint-disable-next-line no-control-regex, style/max-len -- Finding control characters is the purpose.
const CONTROLS = /(?:\x1b\[|\x9b)([0-?]*)[ -/]*([@-~])|(?:\x1b\[|\x9b)[0-?]*[ -/]*$|(?:\x1b[\]PX^_]|[\x90\x98\x9d-\x9f])[\s\S]*?(?:\x07|\x1b\\|\x9c|$)|\x1b[ -/]*[0-~]?|[\0-\x08\x0a-\x1f\x7f-\x9f]/g;

// eslint-disable-next-line no-control-regex -- See above. Most lines have none, and this finds that out cheaply.
const SUSPECT = /[\0-\x08\x0a-\x1f\x7f-\x9f]/;

const PALETTE: readonly AnsiColour[] = ["mute", "red", "green", "yellow", "blue", "magenta", "cyan", "ink"];

const PLAIN: AnsiStyle = {};

/** Finds the nearest theme colour, so that text stays legible in both themes whatever was asked for. */
function matchColour(red: number, green: number, blue: number): AnsiColour {
    const highest: number = Math.max(red, green, blue);
    const range: number = highest - Math.min(red, green, blue);

    if (range < 48) {
        return highest < 160 ? "mute" : "ink";
    }

    let hue: number;

    if (highest === red) {
        hue = (green - blue) / range;
    } else if (highest === green) {
        hue = 2 + (blue - red) / range;
    } else {
        hue = 4 + (red - green) / range;
    }

    const degrees: number = (hue * 60 + 360) % 360;

    if (degrees < 20 || degrees >= 330) {
        return "red";
    }

    if (degrees < 70) {
        return "yellow";
    }

    if (degrees < 165) {
        return "green";
    }

    if (degrees < 200) {
        return "cyan";
    }

    return degrees < 265 ? "blue" : "magenta";
}

function matchIndex(index: number): AnsiColour | undefined {
    if (index < 16) {
        // The bright half repeats the first, except that its black is a grey on every terminal.
        return PALETTE[index % 8];
    }

    if (index > 255) {
        return undefined;
    }

    if (index >= 232) {
        return index < 244 ? "mute" : "ink";
    }

    const [red, green, blue] = [Math.floor((index - 16) / 36), Math.floor((index - 16) / 6) % 6, (index - 16) % 6];

    return matchColour(red * 51, green * 51, blue * 51);
}

interface Extended {
    readonly colour: AnsiColour | undefined;
    /** How many parameters the colour took after the one that announced it. */
    readonly taken: number;
}

function readExtended(codes: readonly number[]): Extended {
    const [mode, first = NaN, second = NaN, third = NaN] = codes;

    if (mode === 5) {
        return {colour: matchIndex(first), taken: 2};
    }

    if (mode === 2) {
        const known: boolean = [first, second, third].every(value => value >= 0 && value <= 255);

        return {colour: known ? matchColour(first, second, third) : undefined, taken: 4};
    }

    return {colour: undefined, taken: codes.length};
}

function applyCode(style: AnsiStyle, code: number): AnsiStyle {
    switch (code) {
        case 0:
            return PLAIN;
        case 1:
            return {...style, bold: true};
        case 2:
            return {...style, faint: true};
        case 3:
            return {...style, italic: true};
        case 4:
            return {...style, underline: true};
        case 7:
            return {...style, inverse: true};
        case 9:
            return {...style, struck: true};
        case 22:
            return {...style, bold: false, faint: false};
        case 23:
            return {...style, italic: false};
        case 24:
            return {...style, underline: false};
        case 27:
            return {...style, inverse: false};
        case 29:
            return {...style, struck: false};
        case 39:
            return {...style, colour: undefined};
        case 49:
            return {...style, wash: undefined};
        default:
            break;
    }

    if ((code >= 30 && code <= 37) || (code >= 90 && code <= 97)) {
        return {...style, colour: PALETTE[code % 10]};
    }

    if ((code >= 40 && code <= 47) || (code >= 100 && code <= 107)) {
        return {...style, wash: PALETTE[code % 10]};
    }

    return style;
}

function applyCodes(style: AnsiStyle, parameters: string): AnsiStyle {
    const groups: readonly string[] = parameters.split(";");

    let next: AnsiStyle = style;

    for (let index = 0; index < groups.length; index++) {
        const [head = "", ...rest] = (groups[index] ?? "").split(":");
        const code: number = head === "" ? 0 : Number(head);

        if (code !== 38 && code !== 48) {
            // `4:0` is the one variant that switches something off.
            next = applyCode(next, code === 4 && rest[0] === "0" ? 24 : code);

            continue;
        }

        let extended: Extended;

        if (rest.length > 0) {
            // With colons, a true colour may name a colour space first, which is usually empty.
            const parts: readonly string[] = rest[0] === "2" && rest.length > 4 ? ["2", ...rest.slice(2)] : rest;

            extended = readExtended(parts.map(Number));
        } else {
            extended = readExtended(groups.slice(index + 1).map(Number));
            index += extended.taken;
        }

        next = code === 38 ? {...next, colour: extended.colour} : {...next, wash: extended.colour};
    }

    return next;
}

/** A carriage return starts the line again, which progress bars use to redraw themselves. The last version counts. */
function skipRedrawn(line: string): string {
    return line.includes("\r") ? line.split("\r").findLast(part => part !== "") ?? "" : line;
}

/** Reads the colours of one line and drops every other control sequence. Each line starts without a style. */
export function parseAnsi(line: string): readonly AnsiSegment[] {
    if (!SUSPECT.test(line)) {
        return line === "" ? [] : [{text: line}];
    }

    const source: string = skipRedrawn(line);
    const segments: AnsiSegment[] = [];

    let style: AnsiStyle = PLAIN;
    let start = 0;
    let text = "";

    function closeSegment(): void {
        if (text !== "") {
            segments.push({...style, text});

            text = "";
        }
    }

    for (const match of source.matchAll(CONTROLS)) {
        const [sequence, parameters = "", final] = match;

        text += source.slice(start, match.index);
        start = match.index + sequence.length;

        // Parameters that begin with one of these belong to a terminal's private commands.
        if (final === "m" && !/^[<=>?]/.test(parameters)) {
            closeSegment();

            style = applyCodes(style, parameters);
        }
    }

    text += source.slice(start);

    closeSegment();

    return segments;
}

/** The characters of a line that somebody would see. */
export function stripAnsi(line: string): string {
    return SUSPECT.test(line) ? skipRedrawn(line).replace(CONTROLS, "") : line;
}

const WIDE = /[ᄀ-ᅟ⺀-꓏가-힣豈-﫿︰-﹯＀-｠\u{1f300}-\u{1faff}]/gu;

/** Estimates how many columns a line fills. Whoever lays it out corrects the estimate after drawing it. */
export function countCells(line: string): number {
    const text: string = stripAnsi(line);
    const tabs: number = text.includes("\t") ? text.split("\t").length - 1 : 0;

    return text.length + tabs * 6 + (/^[\0-\x7f]*$/.test(text) ? 0 : text.match(WIDE)?.length ?? 0);
}

/** Splits segments where a search match begins and ends, regardless of letter case. */
export function markMatches(
    segments: readonly AnsiSegment[],
    needle: string,
): readonly (AnsiSegment & {readonly matched?: boolean})[] {
    const plain: string = segments.map(segment => segment.text).join("").toLowerCase();
    const wanted: string = needle.toLowerCase();

    if (wanted === "" || !plain.includes(wanted)) {
        return segments;
    }

    const edges: number[] = [];

    for (let index = plain.indexOf(wanted); index !== -1; index = plain.indexOf(wanted, index + wanted.length)) {
        edges.push(index, index + wanted.length);
    }

    const pieces: (AnsiSegment & {matched?: boolean})[] = [];

    let offset = 0;
    let passed = 0;

    for (const segment of segments) {
        const end: number = offset + segment.text.length;

        let start: number = offset;

        while (start < end) {
            const edge: number = Math.min(edges[passed] ?? end, end);

            if (edge > start) {
                pieces.push({
                    ...segment,
                    text: segment.text.slice(start - offset, edge - offset),
                    ...(passed % 2 === 1 ? {matched: true} : {}),
                });

                start = edge;
            }

            if (edges[passed] === start) {
                passed++;
            }
        }

        offset = end;
    }

    return pieces;
}
