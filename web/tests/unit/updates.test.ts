// @vitest-environment node
import {describe, expect, it} from "vitest";

import {ApiError, type Schema} from "@/api/client";
import {
    buildSettings,
    describeWindow,
    draftSettings,
    findProblem,
    isOutdated,
    isReplacing,
    pollPeriod,
    runControls,
    wasReplacedSince,
} from "@/features/updates/update-state";

const settings: Schema<"UpdateSettings"> = {
    revision: 4,
    channel: "stable",
    automatic: "patch",
    pin: {version: "1.4.0", untilChannelRelease: true},
    timeZone: "Australia/Sydney",
    windows: [{days: ["sunday", "saturday"], start: "03:00", durationMinutes: 90}],
    batchSize: 2,
    failureLimit: 1,
    settleSeconds: 60,
    snapshotDays: 7,
};

function run(update: Partial<Schema<"UpdateRun">> = {}): Schema<"UpdateRun"> {
    return {
        id: "r1",
        state: "running",
        stage: "checking",
        selection: "all",
        fromVersion: "1.4.0",
        toVersion: "1.5.0",
        automatic: false,
        snapshot: "automatic",
        batchSize: 1,
        failureLimit: 1,
        agents: {total: 0, pending: 0, running: 0, succeeded: 0, restored: 0, failed: 0, skipped: 0, cancelled: 0},
        createdAt: "2026-11-30T04:00:00Z",
        ...update,
    };
}

describe("update state", () => {
    it("offers only the controls that a run's state allows", () => {
        expect(runControls("running")).toEqual({pause: true, resume: false, cancel: true});
        expect(runControls("stopped")).toEqual({pause: false, resume: true, cancel: true});
        expect(runControls("succeeded")).toEqual({pause: false, resume: false, cancel: false});
    });

    it("treats an unreachable or updating server as replacement and keeps polling", () => {
        const updating = new ApiError("updating", "Updating.", 503);

        expect(isReplacing(updating)).toBe(true);
        expect(isReplacing(new ApiError("unreachable", "", 0))).toBe(true);
        expect(isReplacing(new ApiError("forbidden", "", 403))).toBe(false);
        expect(pollPeriod(run({state: "succeeded"}), updating)).toBe(3000);
        expect(pollPeriod(run(), null)).toBe(3000);
        expect(pollPeriod(undefined, null)).toBe(60_000);
    });

    it("notices that the server changed after the dashboard was loaded", () => {
        expect(isOutdated("1.4.0", "1.5.0")).toBe(true);
        expect(isOutdated("1.4.0", "1.4.0")).toBe(false);
        expect(isOutdated(undefined, "1.5.0")).toBe(false);

        const replaced = run({
            server: {component: "server", state: "succeeded", toVersion: "1.5.0", finishedAt: "2026-11-30T04:10:00Z"},
        });

        expect(wasReplacedSince(replaced, Date.parse("2026-11-30T04:00:00Z"))).toBe(true);
        expect(wasReplacedSince(replaced, Date.parse("2026-11-30T04:20:00Z"))).toBe(false);
        expect(wasReplacedSince(run(), 0)).toBe(false);
    });

    it("keeps the revision and the whole settings through an edit", () => {
        const {windows, ...rest} = settings;

        expect(buildSettings(draftSettings(settings))).toEqual({
            ...rest,
            windows: [{...windows[0]!, days: ["saturday", "sunday"]}],
        });

        expect(buildSettings({...draftSettings(settings), pinned: " "})).not.toHaveProperty("pin");
    });

    it("refuses drafts that the server would refuse", () => {
        const draft = draftSettings(settings);

        expect(findProblem(draft)).toBeUndefined();
        expect(findProblem({...draft, pinned: "v1.4.0"})).toContain("leading v");
        expect(findProblem({...draft, windows: [{days: [], start: "03:00", minutes: "60"}]})).toContain("one day");
        expect(findProblem({...draft, batchSize: "0"})).toContain("1 to 100");
    });

    it("describes a maintenance window", () => {
        expect(describeWindow(settings.windows[0]!)).toBe("Saturday, Sunday from 03:00 for 1 h 30 min");
    });
});
