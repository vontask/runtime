// @vitest-environment node
import {describe, expect, it} from "vitest";

import {describeCron, formatSeconds} from "@/features/workflows/workflow-text";

describe("schedules", () => {
    it("read as words when their times are simple", () => {
        expect(describeCron("0 3 * * *")).toBe("Every day at 03:00");
        expect(describeCron("0 4 * * 0")).toBe("Every Sunday at 04:00");
    });

    it("leave an expression alone when words would misstate it", () => {
        expect(describeCron("0 3 1-7 * 1")).toBeUndefined();
        expect(describeCron("0 3 * 6 *")).toBeUndefined();
        expect(describeCron("nonsense")).toBeUndefined();
    });
});

describe("durations", () => {
    it("leave out the units that are zero", () => {
        expect(formatSeconds(1)).toBe("1 second");
        expect(formatSeconds(300)).toBe("5 minutes");
        expect(formatSeconds(90)).toBe("1 minute 30 seconds");
    });
});
