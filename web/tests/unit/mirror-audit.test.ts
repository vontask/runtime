// @vitest-environment node
import {readdirSync, readFileSync} from "node:fs";

import {describe, expect, it} from "vitest";

import {describeAudit, describeOutcome, type AuditRecord} from "@/features/history/audit-text";

const CONTROL = "../internal/control";

/** The server's own sources, so that a new action or code cannot be added without words for it. */
function readSources(...paths: readonly string[]): string {
    return paths.map(path => readFileSync(`${CONTROL}/${path}`, "utf8")).join("\n");
}

function collect(text: string, pattern: RegExp): readonly string[] {
    return [...new Set(Array.from(text.matchAll(pattern), match => match[1] ?? ""))];
}

const SOURCES: string = readSources(
    ...readdirSync(`${CONTROL}/mirrors`, {recursive: true, encoding: "utf8"})
        .filter(name => name.endsWith(".go") && !name.endsWith("_test.go"))
        .map(name => `mirrors/${name}`),
);

// The two codes of outgoing deliveries that a mirror shares.
const SHARED: readonly string[] = collect(
    readSources("delivery/transport.go"), /const Code(?:Address|Credential) = "([a-z_]+)"/g,
);

// A file name, an event that is not audited, and the two changes that a proposal can ask for.
const OTHERS: ReadonlySet<string> = new Set(["mirror.json", "mirror.advanced", "mirror.update", "mirror.delete"]);

const ACTIONS: readonly string[] = collect(SOURCES, /"(mirror(?:_recovery)?\.[a-z_]+)"/g)
    .filter(action => !OTHERS.has(action));

const CODES: readonly string[] = [
    ...SHARED,
    ...collect(SOURCES, /\b[cC]ode[A-Z]\w*\s*=\s*"([a-z_]+)"/g),
    ...collect(readSources("httpapi/generated/generated.go"), /MirrorDivergenceCode = "([a-z_]+)"/g),
];

describe("mirror records", () => {
    it("words every action", () => {
        expect(ACTIONS.length).toBeGreaterThanOrEqual(16);

        const unworded = ACTIONS.filter(action => !describeAudit({action}).title.toLowerCase().includes("mirror"));

        expect(unworded).toEqual([]);
    });

    it("words every code, and shows it only as words", () => {
        expect(CODES.length).toBeGreaterThanOrEqual(29);

        const unworded = CODES.filter(code => {
            const record = {action: "mirror.failed", code, outcome: "failed", occurrences: 1} as AuditRecord;

            return !describeAudit(record).title.includes(": ") || describeOutcome(record) !== "Failed";
        });

        expect(unworded).toEqual([]);
    });

    it("reads as a sentence", () => {
        expect(describeAudit({action: "mirror.diverged", code: "foreign_commits"}).title)
            .toBe("Mirror stopped: the branch has commits that Runtime did not make");

        expect(describeAudit({action: "mirror.failed", code: "access_denied"}).title)
            .toBe("Could not copy to the mirror: access was denied");

        expect(describeAudit({action: "mirror_recovery.completed", details: {dryRun: true}}).title)
            .toBe("Planned a recovery from the mirror");
    });
});
