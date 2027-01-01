import type {Schema} from "../../src/api/client";

const MIB = 1024 ** 2;

export const searchPreferences: Schema<"FileSearchPreferences"> = {
    options: {},
    defaults: {entries: 5000, fileBytes: MIB, totalBytes: 32 * MIB, results: 50, fileMatches: 3, seconds: 10},
    maxima: {entries: 50_000, fileBytes: 8 * MIB, totalBytes: 256 * MIB, results: 200, fileMatches: 20, seconds: 30},
    lowered: [],
};

export const savedSearch: Schema<"FileSearchPreferences"> = {
    ...searchPreferences,
    options: {contentRegex: true, entries: 20_000},
};

export const searchResult: Schema<"FileSearchResult"> = {
    path: "",
    matches: [{
        path: "logs/latest.log",
        entry: {
            name: "latest.log", kind: "file", size: 9 * MIB, modifiedAt: "2026-12-31T09:12:00Z", mode: 0o644,
            executable: false, managed: false, drifted: false, rendered: false,
        },
        lines: [
            {number: 214, text: "[09:02:11 WARN]: Region 12 took 142 ms to save"},
            {number: 388, text: "[09:07:45 WARN]: Region 8 took 207 ms to save"},
            {number: 401, text: "[09:08:02 WARN]: Region 8 took 161 ms to save"},
        ],
        moreLines: true,
    }],
    truncated: true,
    skipped: 4,
    scanned: 20_000,
    limits: {entries: 20_000, fileBytes: MIB, totalBytes: 32 * MIB, results: 50, fileMatches: 3, seconds: 10},
    limitedBy: ["fileBytes", "entries"],
    scannedBytes: 18 * MIB,
    partialFiles: 2,
    skips: {protected: 1, secret: 2, link: 1, special: 0, unreadable: 0},
};
