type Limit = "count" | "period" | "grace";

export const LONGEST: Readonly<Record<Limit, number>> = {count: 100_000, period: 36_500, grace: 3650};

export function countDays(quantity: number): string {
    return `${quantity.toLocaleString("en-AU")} ${quantity === 1 ? "day" : "days"}`;
}

/** Says what a pair of limits keeps. Either limit is enough to keep something. */
export function describeLimits(newest: number | undefined, days: number | undefined): string {
    const parts: readonly string[] = [
        ...(newest === undefined ? [] : [`the newest ${newest.toLocaleString("en-AU")}`]),
        ...(days === undefined ? [] : [`those younger than ${countDays(days)}`]),
    ];

    return parts.length === 0 ? "All are kept" : `Keep ${parts.join(", and ")}`;
}

/** Reads a limit as typed. An empty one is no limit, and an unusable one is NaN. */
export function readLimit(typed: string, kind: Limit): number | undefined {
    const text: string = typed.trim();

    if (text === "") {
        return kind === "grace" ? Number.NaN : undefined;
    }

    const value: number = /^\d+$/.test(text) ? Number(text) : Number.NaN;

    return value >= 1 && value <= LONGEST[kind] ? value : Number.NaN;
}
