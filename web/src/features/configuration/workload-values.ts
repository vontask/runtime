/** Either the value that the text stands for, or a sentence that says how to correct it. */
export type Parsed = number | string;

/** Shows a stored number as text. Anything that is not a whole number appears as it was stored. */
export function readText(value: unknown, write: (value: number) => string): string {
    if (value === undefined || value === null) {
        return "";
    }

    return typeof value === "number" && Number.isInteger(value) && value >= 0 ? write(value) : JSON.stringify(value);
}

const BINARY_UNITS = [["TiB", 1024 ** 4], ["GiB", 1024 ** 3], ["MiB", 1024 ** 2], ["KiB", 1024]] as const;
const DECIMAL_UNITS = [["TB", 1000 ** 4], ["GB", 1000 ** 3], ["MB", 1000 ** 2], ["KB", 1000]] as const;

const SIZE_UNITS: ReadonlyMap<string, number> = new Map(
    [...BINARY_UNITS, ...DECIMAL_UNITS, ["B", 1] as const].map(([unit, factor]) => [unit.toLowerCase(), factor]),
);

const TIME_UNITS: ReadonlyMap<string, number> = new Map([["s", 1], ["min", 60], ["h", 3600]]);

const MEASURE = /^(\d+(?:\.\d+)?)\s*([a-z]*)$/i;

/** A size always needs a unit, because a bare number would be read as megabytes by some and as bytes by others. */
export function parseSize(text: string): Parsed {
    const [, amount, unit = ""] = MEASURE.exec(text.trim()) ?? [];
    const factor: number | undefined = SIZE_UNITS.get(unit.toLowerCase());

    if (amount === undefined || factor === undefined) {
        return "Enter a number followed by a unit, such as 512 MiB or 2 GiB.";
    }

    const size: number = Math.round(Number(amount) * factor);

    return Number.isSafeInteger(size) ? size : "This size is too large.";
}

/** Writes a size so that reading it again gives exactly the same number of bytes. */
export function writeSize(size: number): string {
    const exact = [...BINARY_UNITS, ...DECIMAL_UNITS].find(([, factor]) => size >= factor && size % factor === 0);

    return exact === undefined ? `${size} B` : `${size / exact[1]} ${exact[0]}`;
}

/** Reads a number of cores and returns thousandths of one. */
export function parseCores(text: string): Parsed {
    const trimmed: string = text.trim();

    return /^\d+(\.\d{1,3})?$/.test(trimmed)
        ? Math.round(Number(trimmed) * 1000)
        : "Enter a number of cores with up to three decimal places, such as 1.5.";
}

export function writeCores(millis: number): string {
    return String(millis / 1000);
}

export function parseCount(text: string): Parsed {
    const trimmed: string = text.trim();

    return /^\d{1,15}$/.test(trimmed) ? Number(trimmed) : "Enter a whole number.";
}

export function writeCount(count: number): string {
    return String(count);
}

/** Reads a period and returns seconds. */
export function parsePeriod(text: string): Parsed {
    const [, amount, unit = ""] = MEASURE.exec(text.trim()) ?? [];
    const factor: number | undefined = TIME_UNITS.get(unit.toLowerCase());
    const seconds: number = Number(amount) * (factor ?? 1);

    return factor !== undefined && Number.isInteger(seconds)
        ? seconds
        : "Enter a number followed by a unit, such as 90 s, 10 min, or 1 h.";
}

export function writePeriod(seconds: number): string {
    const exact = [...TIME_UNITS].findLast(([, factor]) => seconds >= factor && seconds % factor === 0);

    return exact === undefined ? `${seconds} s` : `${seconds / exact[1]} ${exact[0]}`;
}
