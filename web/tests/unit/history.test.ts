// @vitest-environment node
import {describe, expect, it, vi} from "vitest";

import {api, ApiError} from "@/api/client";
import {readOmission} from "@/features/drafts/revert-dialog";
import {describeOutcome, type AuditRecord} from "@/features/history/audit-text";
import {countCriteria, createFilter, NO_CRITERIA} from "@/features/history/criteria";
import {fetchExport, inspectExport} from "@/features/history/export";

const HEADER = JSON.stringify({type: "header", complete: true, through: 42});
const RECORD = JSON.stringify({type: "record", sequence: 42});
const TRAILER = JSON.stringify({type: "trailer", checkpoint: {}});

describe("createFilter", () => {
    it("leaves out what does not narrow the list", () => {
        expect(createFilter(NO_CRITERIA)).toEqual({});
        expect(countCriteria({...NO_CRITERIA, action: "  "})).toBe(0);
    });

    it("covers the whole last day", () => {
        const {from, to} = createFilter({...NO_CRITERIA, first: "2026-11-30", last: "2026-11-30"});

        expect(from).toBe(new Date(2026, 10, 30).toISOString());
        expect(to).toBe(new Date(2026, 11, 1).toISOString());
    });
});

describe("inspectExport", () => {
    it("accepts a file that ends with its trailer", () => {
        const text = `${[HEADER, RECORD, TRAILER].join("\n")}\n`;

        expect(inspectExport(text, text)).toEqual({complete: true, through: 42});
    });

    it("refuses a file that was cut short, even in the middle of its trailer", () => {
        const files = ["", HEADER, `${HEADER}\n${RECORD}\n`, `${HEADER}\n${TRAILER.slice(0, -4)}`, TRAILER];

        for (const text of files) {
            expect(() => inspectExport(text, text)).toThrow("cut short");
        }
    });
});

it("reads what a refused revert left out", () => {
    const skipped = [{path: "a.txt", code: "changed_since"}];

    expect(readOmission(new ApiError("nothing_to_revert", "Nothing", 422, {skipped, incomplete: true})))
        .toEqual({skipped, incomplete: true});

    expect(readOmission(new ApiError("forbidden", "No", 403))).toBeUndefined();
});

it("explains a transfer that broke off instead of saving what arrived", async () => {
    const request = vi.spyOn(api, "POST").mockRejectedValue(new TypeError("network error"));

    await expect(fetchExport("w", {}, 3)).rejects.toMatchObject({code: "unreachable"});

    request.mockRestore();
});

it("says how a record differs from an ordinary success", () => {
    const record: AuditRecord = {
        id: "a",
        at: "2026-11-30T04:20:00Z",
        actor: {kind: "user", name: "Mira"},
        action: "grant.created",
        outcome: "succeeded",
        occurrences: 1,
        resourceKind: "grant",
    };

    expect(describeOutcome(record)).toBeUndefined();

    expect(describeOutcome({...record, outcome: "denied", code: "forbidden", occurrences: 3}))
        .toBe("Refused: missing permission, 3 times");

    expect(describeOutcome({...record, outcome: "failed", code: "hook_timed_out"})).toBe("Failed: hook timed out");
});
