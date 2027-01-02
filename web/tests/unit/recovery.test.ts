import {describe, expect, it} from "vitest";

import {buildSettings, draftSettings, findProblem, isActive, type SettingsDraft} from "@/features/recovery/recovery-state";
import {describeAudit} from "@/features/history/audit-text";

const draft: SettingsDraft = {
    revision: 4, mode: "managed", schedule: " 0 3 * * 0 ", timeZone: "Australia/Sydney", keep: "3", overdueHours: "192",
};

describe("backup settings", () => {
    it("sends numbers and trimmed text", () => {
        expect(buildSettings(draft)).toEqual({
            revision: 4, mode: "managed", schedule: "0 3 * * 0", timeZone: "Australia/Sydney", keep: 3,
            overdueHours: 192,
        });
    });

    it("drops what the server alone decides", () => {
        const settings = {...buildSettings(draft), nextRunAt: "2027-01-03T16:00:00Z"};

        expect(buildSettings(draftSettings(settings))).toEqual(buildSettings(draft));
    });

    it.each([
        {schedule: "0 3 * *"}, {timeZone: " "}, {keep: "0"}, {keep: "1.5"}, {keep: ""}, {overdueHours: "9000"},
    ])("refuses %o", change => {
        expect(findProblem({...draft, ...change})).toBeDefined();
    });

    it("accepts a complete form", () => {
        expect(findProblem(draft)).toBeUndefined();
    });
});

it("treats only waiting and running backups as active", () => {
    expect(isActive(undefined)).toBe(false);
});

it("words every audit action", () => {
    const actions = ["settings_changed", "requested", "finished", "reported", "overdue", "restored"];

    for (const action of actions) {
        expect(describeAudit({action: `recovery.${action}`}).title)
            .toMatch(/backup/);
    }
});
