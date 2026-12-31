import {beforeEach, describe, expect, it} from "vitest";

import {
    clearDeparture,
    explainArrival,
    readDeparture,
    readDestination,
    storeDeparture,
} from "@/features/identity/entry";

beforeEach(() => sessionStorage.clear());

describe("the address after signing in", () => {
    it("stays on this origin", () => {
        expect(readDestination("/tidewater/agents?env=live")).toBe("/tidewater/agents?env=live");

        for (const next of [
            undefined, "https://evil.example/", "//evil.example/", "/\\evil.example/", "javascript:alert(1)", "tidewater",
        ]) {
            expect(readDestination(next)).toBe("/");
        }
    });

    it("survives a visit to the identity provider and is used once", () => {
        expect(readDeparture()).toBeUndefined();

        storeDeparture("/tidewater/agents");

        expect(readDeparture()).toBe("/tidewater/agents");

        clearDeparture();

        expect(readDeparture()).toBeUndefined();

        storeDeparture("https://evil.example/");

        expect(readDeparture()).toBe("/");
    });
});

describe("a failed sign-in through a provider", () => {
    it("is explained in fixed words, whatever the address says", () => {
        expect(explainArrival(undefined)).toBeUndefined();
        expect(explainArrival("provider_unavailable")?.message).toContain("You can still sign in with a password");
        expect(explainArrival("Call 555-0100")?.message).toBe("The sign-in did not finish. Try again.");
    });
});
