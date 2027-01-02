// @vitest-environment node
import {readdirSync, readFileSync} from "node:fs";

import {describe, expect, it} from "vitest";

import {describeAudit, describeOutcome, type AuditRecord} from "@/features/history/audit-text";

const INTERNAL = "../internal";

/** The server's and updater's own sources, so that a new action or code cannot be added without words for it. */
function readSources(...directories: readonly string[]): string {
    return directories.flatMap(directory => readdirSync(`${INTERNAL}/${directory}`, {encoding: "utf8"})
        .filter(name => name.endsWith(".go") && !name.endsWith("_test.go"))
        .map(name => readFileSync(`${INTERNAL}/${directory}/${name}`, "utf8"))).join("\n");
}

function collect(text: string, pattern: RegExp): readonly string[] {
    return [...new Set(Array.from(text.matchAll(pattern), match => match[1] ?? ""))];
}

const CONTROL: string = readSources("control/updates");

const ACTIONS: readonly string[] = collect(
    CONTROL, /(?:record\(ctx, [\w.]+, |Action: |action = |, )"((?:agent\.update_finished|update\.[a-z_]+))"/g,
);

const CODES: readonly string[] = [
    ...collect(readSources("updater"), /(?:&fault\{|classify\(err, )"([a-z_]+)"/g),
    ...collect(CONTROL, /fault\.(?:Conflict|Unavailable)\(\s*"(update_[a-z_]+)"/g),
    ...collect(CONTROL, /entry\.Code = [\w.]+, "([a-z_]+)"/g),
];

describe("update records", () => {
    it("words every action", () => {
        expect(ACTIONS.length).toBeGreaterThanOrEqual(9);

        const unworded = ACTIONS.filter(action => !/ (?:update|updating|releases)/.test(describeAudit({action}).title));

        expect(unworded).toEqual([]);
    });

    it("words every code, and shows it only as words", () => {
        expect(CODES.length).toBeGreaterThanOrEqual(14);

        const unworded = CODES.filter(code => {
            const record = {action: "update.started", code, outcome: "failed", occurrences: 1} as AuditRecord;

            return !describeAudit(record).title.includes(": ") || describeOutcome(record) !== "Failed";
        });

        expect(unworded).toEqual([]);
    });

    it("reads as a sentence", () => {
        const details = {from: "1.0.0", to: "1.1.0", state: "failed", code: "migration_failed"};

        expect(describeAudit({action: "update.finished", details}))
            .toEqual({title: "Could not update Runtime: a migration failed", subject: undefined, detail: "1.1.0"});

        const restored = {action: "agent.update_finished", code: "update_failed", details: {state: "restored"}};

        expect(describeAudit(restored).title)
            .toBe(
                "Could not update the agent on a machine, so its previous version was restored: "
                    + "the new version is not in place",
            );

        expect(describeAudit({action: "update.settings_changed"}).title).toBe("Changed the update settings");
    });
});
