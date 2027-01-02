// @vitest-environment node
import {describe, expect, it} from "vitest";

import type {Schema} from "@/api/client";
import {
    describeSource,
    describeTakenVolume,
    verificationLabel,
} from "@/features/fleet/takeover-provenance";

const source: Schema<"TakenVolumeSource"> = {
    instanceId: "00000000-0000-7000-8000-000000000001",
    instanceName: "southmere-production-3",
    agentId: "00000000-0000-7000-8000-000000000002",
    placement: 2,
    provider: "docker",
};

describe("takeover provenance", () => {
    it("names the source and verification state of a taken volume", () => {
        const taken: Schema<"TakenVolume"> = {
            volume: "world",
            sourceVolume: "world-old",
            source,
            capturedAt: "2026-11-30T04:00:00Z",
            verifiedAt: "2026-11-30T04:02:00Z",
            verification: "verified",
        };

        expect(verificationLabel(taken.verification)).toBe("Confirmed");
        expect(describeSource(source)).toBe("southmere-production-3, placement 2, docker");

        expect(describeTakenVolume(taken)).toBe(
            "world from world-old: southmere-production-3, placement 2, docker; confirmed",
        );
    });

    it("says honestly when the source is unavailable", () => {
        const taken: Schema<"TakenVolume"> = {
            volume: "world",
            sourceVolume: "world",
            capturedAt: "2026-11-30T04:00:00Z",
            verification: "unavailable",
        };

        expect(describeSource(undefined)).toBe("Source unavailable");
        expect(verificationLabel(taken.verification)).toBe("Cannot be confirmed");
        expect(describeTakenVolume(taken)).toBe("world from world: Source unavailable; cannot be confirmed");
        expect(verificationLabel("pending")).toBe("Waiting for confirmation");
        expect(verificationLabel("unverified")).toBe("Not confirmed");
    });
});
