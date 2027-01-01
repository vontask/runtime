import {describe, expect, it} from "vitest";

import {
    countOptions,
    describeBounds,
    describeLimited,
    describeProgress,
    describeSkips,
    PLAIN_SEARCH,
    readSearch,
    writeSearchOptions,
} from "@/features/sessions/file-search-text";

import {searchPreferences, searchResult} from "../visual/search-fixtures";

const {maxima} = searchPreferences;

describe("search options", () => {
    it("returns what was saved", () => {
        const saved = {nameRegex: true, caseSensitive: true, fileBytes: 1_500_001, totalBytes: 1024 ** 2, seconds: 20};
        const draft = readSearch(saved);

        expect(writeSearchOptions(draft, maxima)).toEqual({options: saved, problems: {}});
        expect(countOptions(draft)).toBe(5);
    });

    it("leaves out what was not chosen", () => {
        expect(writeSearchOptions(PLAIN_SEARCH, maxima)).toEqual({options: {}, problems: {}});
        expect(countOptions(PLAIN_SEARCH)).toBe(0);
    });

    it.each([
        ["entries", "0"], ["entries", "50001"], ["entries", "many"], ["entries", "-1"], ["seconds", "31"],
        ["fileBytes", "9 MiB"], ["fileBytes", "0"], ["totalBytes", "1 parsec"],
    ] as const)("refuses %s of %s", (name, text) => {
        const draft = {...PLAIN_SEARCH, limits: {...PLAIN_SEARCH.limits, [name]: text}};
        const {options, problems} = writeSearchOptions(draft, maxima);

        expect(options).toEqual({});
        expect(problems[name]).toBeTruthy();
    });

    it("accepts a maximum", () => {
        const draft = {...PLAIN_SEARCH, limits: {...PLAIN_SEARCH.limits, fileBytes: "8 MiB", seconds: " 30 "}};

        expect(writeSearchOptions(draft, maxima)).toEqual({
            options: {fileBytes: 8 * 1024 ** 2, seconds: 30},
            problems: {},
        });
    });

    it("states chosen limits before the usual ones", () => {
        expect(describeBounds({entries: 20_000}, searchPreferences)).toContain("up to 20,000 entries");
        expect(describeBounds({}, searchPreferences)).toContain("up to 5,000 entries");
    });
});

describe("search results", () => {
    it("says what was examined and skipped", () => {
        expect(describeProgress(searchResult)).toBe("1 match in 20,000 entries and 18 MiB of content.");
        expect(describeSkips(searchResult)).toBe("Skipped 4: 1 protected, 2 may contain secrets, 1 link.");
    });

    it("knows only the number skipped by an older agent", () => {
        const {skips: _, ...older} = searchResult;

        expect(describeSkips(older)).toBe("Skipped 4.");
        expect(describeSkips({...older, skipped: 0})).toBeUndefined();
    });

    it("names every limit", () => {
        const limitedBy = ["entries", "fileBytes", "totalBytes", "results", "seconds", "response", "unknown"] as const;
        const reasons = describeLimited({...searchResult, limitedBy: [...limitedBy]});

        expect(new Set(reasons).size).toBe(limitedBy.length);
        expect(reasons[0]).toContain("20,000");
        expect(reasons[1]).toContain("2 larger files");
        expect(describeLimited({...searchResult, limitedBy: []})).toEqual([]);
    });
});
