import type {Schema} from "@/api/client";
import {formatBytes} from "@/features/configuration/layers";
import {parseCount, parseSize, writeSize, type Parsed} from "@/features/configuration/workload-values";

export type SearchLimits = Schema<"FileSearchLimits">;

export type LimitName = keyof SearchLimits;

type SearchOptions = Schema<"FileSearchOptions">;
type SearchPreferences = Schema<"FileSearchPreferences">;
type SearchResult = Schema<"FileSearchResult">;

/** What the form edits. Empty text leaves a limit to the installation. */
export interface SearchDraft {
    readonly nameRegex: boolean;
    readonly contentRegex: boolean;
    readonly caseSensitive: boolean;
    readonly limits: Readonly<Record<LimitName, string>>;
}

interface LimitField {
    readonly name: LimitName;
    readonly label: string;
    readonly size: boolean;
}

export const LIMIT_FIELDS: readonly LimitField[] = [
    {name: "entries", label: "Files and folders examined", size: false},
    {name: "fileBytes", label: "Content read per file", size: true},
    {name: "totalBytes", label: "Content read altogether", size: true},
    {name: "results", label: "Matches returned", size: false},
    {name: "fileMatches", label: "Lines returned per file", size: false},
    {name: "seconds", label: "Seconds", size: false},
];

const NO_LIMITS: SearchDraft["limits"] = {
    entries: "", fileBytes: "", totalBytes: "", results: "", fileMatches: "", seconds: "",
};

export const PLAIN_SEARCH: SearchDraft = {
    nameRegex: false, contentRegex: false, caseSensitive: false, limits: NO_LIMITS,
};

/** Writes a limit so that the form can read it again. */
export function writeLimit(name: LimitName, value: number): string {
    return LIMIT_FIELDS.some(field => field.name === name && field.size) ? writeSize(value) : String(value);
}

/** Writes a limit for reading, with separators between thousands. */
export function showLimit(name: LimitName, value: number): string {
    return writeLimit(name, value).replace(/^\d+$/, text => formatCount(Number(text)));
}

export function readSearch(options: SearchOptions): SearchDraft {
    const limits = {...NO_LIMITS};

    for (const {name} of LIMIT_FIELDS) {
        const value: number | undefined = options[name];

        limits[name] = value === undefined ? "" : writeLimit(name, value);
    }

    return {
        nameRegex: options.nameRegex ?? false,
        contentRegex: options.contentRegex ?? false,
        caseSensitive: options.caseSensitive ?? false,
        limits,
    };
}

interface WrittenSearch {
    readonly options: SearchOptions;
    readonly problems: Partial<Record<LimitName, string>>;
}

/** Turns the form into options of the API, or says what to correct. */
export function writeSearchOptions(draft: SearchDraft, maxima: SearchLimits | undefined): WrittenSearch {
    const limits: Partial<Record<LimitName, number>> = {};
    const problems: Partial<Record<LimitName, string>> = {};

    for (const {name, size} of LIMIT_FIELDS) {
        const text: string = draft.limits[name].trim();

        if (text === "") {
            continue;
        }

        const value: Parsed = size ? parseSize(text) : parseCount(text);
        const highest: number = maxima?.[name] ?? Infinity;

        if (typeof value === "string") {
            problems[name] = value;
        } else if (value < 1 || value > highest) {
            problems[name] = `Enter at least ${size ? "1 B" : "1"} and at most ${showLimit(name, highest)}.`;
        } else {
            limits[name] = value;
        }
    }

    return {
        options: {
            ...(draft.nameRegex ? {nameRegex: true} : {}),
            ...(draft.contentRegex ? {contentRegex: true} : {}),
            ...(draft.caseSensitive ? {caseSensitive: true} : {}),
            ...limits,
        },
        problems,
    };
}

export function countOptions(draft: SearchDraft): number {
    return Object.keys(writeSearchOptions(draft, undefined).options).length;
}

/** Sentence before a search, with the limits that will apply. */
export function describeBounds(options: SearchOptions, {defaults}: SearchPreferences): string {
    const bound = (name: LimitName): number => options[name] ?? defaults[name];

    return `Examines up to ${formatCount(bound("entries"))} entries and ${formatBytes(bound("totalBytes"))} of content `
        + `for up to ${formatCount(bound("seconds"))} s, and returns up to ${formatCount(bound("results"))} matches.`;
}

export function describeProgress(result: SearchResult): string {
    const matches: number = result.matches.length;
    const read: string = result.scannedBytes ? ` and ${formatBytes(result.scannedBytes)} of content` : "";

    return `${formatCount(matches)} ${matches === 1 ? "match" : "matches"} in ${formatCount(result.scanned)} `
        + `${result.scanned === 1 ? "entry" : "entries"}${read}.`;
}

/** Says what was left out and why, or nothing. */
export function describeSkips({skipped, skips}: SearchResult): string | undefined {
    if (skipped === 0) {
        return undefined;
    }

    const reasons: readonly string[] = skips === undefined
        ? []
        : ([
            [skips.protected, "protected"],
            [skips.secret, "may contain secrets"],
            [skips.link, skips.link === 1 ? "link" : "links"],
            [skips.special, skips.special === 1 ? "special file" : "special files"],
            [skips.unreadable, "could not be read"],
        ] as const).filter(([count]) => count > 0).map(([count, text]) => `${formatCount(count)} ${text}`);

    return `Skipped ${formatCount(skipped)}${reasons.length === 0 ? "" : `: ${reasons.join(", ")}`}.`;
}

/** Names each limit that kept a search from being complete. */
export function describeLimited({limits, limitedBy, partialFiles = 0}: SearchResult): readonly string[] {
    return limitedBy.map(limit => {
        switch (limit) {
            case "entries":
                return `It examined ${formatCount(limits.entries)} files and folders, and there are more.`;
            case "fileBytes":
                return `It searched only the first ${formatBytes(limits.fileBytes)} of ${formatCount(partialFiles)} `
                    + `${partialFiles === 1 ? "larger file" : "larger files"}.`;
            case "totalBytes":
                return `It read ${formatBytes(limits.totalBytes)} of content, and there is more.`;
            case "results":
                return `It found more than ${formatCount(limits.results)} matches.`;
            case "seconds":
                return `It ran out of time after ${formatCount(limits.seconds)} s.`;
            case "response":
                return "Its matches did not fit into one answer.";
            default:
                return "It reached a limit that the agent did not name.";
        }
    });
}

function formatCount(count: number): string {
    return count.toLocaleString("en-AU");
}
