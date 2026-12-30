import type {Schema} from "@/api/client";

export type Segment = string | Schema<"PatchMatch">;
export type Operation = Schema<"PatchOperation">;

const PLAIN = /^[^.[\]"\s=]+$/;

function formatMember(value: unknown): string {
    // A bare word reads as text. Anything that would parse as another JSON type needs its quotes.
    if (typeof value === "string" && PLAIN.test(value) && !value.includes(",") && parseValue(value) === value) {
        return value;
    }

    return JSON.stringify(value);
}

/** Writes a patch path as `servers[name=lobby]."max.players"`. */
export function formatPath(path: readonly Segment[]): string {
    return path.map((segment, index) => {
        if (typeof segment === "string") {
            return `${index === 0 ? "" : "."}${PLAIN.test(segment) ? segment : JSON.stringify(segment)}`;
        }

        const members: string = Object.entries(segment.match)
            .map(([key, value]) => `${PLAIN.test(key) ? key : JSON.stringify(key)}=${formatMember(value)}`)
            .join(",");

        return `[${members}]`;
    }).join("");
}

class PathReader {
    private index = 0;

    public constructor(private readonly text: string) {
    }

    public get done(): boolean {
        return this.index >= this.text.length;
    }

    public accept(symbol: string): boolean {
        if (this.text[this.index] !== symbol) {
            return false;
        }

        this.index++;

        return true;
    }

    public expect(symbol: string): void {
        if (!this.accept(symbol)) {
            throw new Error(`Expected ${symbol} at character ${this.index + 1}.`);
        }
    }

    /** Reads a quoted JSON string, or a bare word ending at one of the given characters. */
    public word(ends: string): {readonly text: string; readonly quoted: boolean} {
        const start: number = this.index;

        if (this.text[start] === "\"") {
            this.index++;

            while (!this.done && this.text[this.index] !== "\"") {
                this.index += this.text[this.index] === "\\" ? 2 : 1;
            }

            this.expect("\"");

            return {text: JSON.parse(this.text.slice(start, this.index)) as string, quoted: true};
        }

        while (!this.done && !ends.includes(this.text[this.index] ?? "")) {
            this.index++;
        }

        if (start === this.index) {
            throw new Error(`Expected a name at character ${start + 1}.`);
        }

        return {text: this.text.slice(start, this.index), quoted: false};
    }
}

function readMatch(reader: PathReader): Segment {
    const match: Record<string, unknown> = {};

    do {
        const key: string = reader.word("=],").text;

        reader.expect("=");

        const value = reader.word(",]");

        match[key] = value.quoted ? value.text : parseValue(value.text);
    } while (reader.accept(","));

    reader.expect("]");

    return {match};
}

/** Throws an `Error` whose message names the character that could not be read. */
export function parsePath(text: string): Segment[] {
    const reader = new PathReader(text.trim());
    const path: Segment[] = [];

    if (reader.done) {
        throw new Error("Enter a path.");
    }

    while (!reader.done) {
        if (reader.accept("[")) {
            path.push(readMatch(reader));
        } else {
            if (path.length > 0) {
                reader.expect(".");
            }

            path.push(reader.word(".[").text);
        }
    }

    return path;
}

/** Reads JSON where the text is JSON and plain text otherwise, so `25` is a number and `lobby` is text. */
export function parseValue(text: string): unknown {
    try {
        return JSON.parse(text) as unknown;
    } catch {
        return text;
    }
}

export function formatValue(value: unknown): string {
    if (typeof value === "string" && parseValue(value) === value) {
        return value;
    }

    return JSON.stringify(value);
}

export function nameType(value: unknown): string {
    if (value === null) {
        return "null";
    }

    if (Array.isArray(value)) {
        return "list";
    }

    switch (typeof value) {
        case "string":
            return "text";
        case "boolean":
            return "true or false";
        case "object":
            return "mapping";
        default:
            return typeof value;
    }
}
