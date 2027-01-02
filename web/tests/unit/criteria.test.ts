// @vitest-environment node
import {describe, expect, it} from "vitest";

import {createFilter, NO_CRITERIA, readCriteria} from "@/features/history/criteria";

describe("activity filters in the address", () => {
    it("are read back into the filters they came from", () => {
        expect(readCriteria({state: "denied", actor: "token", from: "2026-11-01", resource: "r1", env: "staging"}))
            .toEqual({...NO_CRITERIA, outcome: "denied", actor: "token", first: "2026-11-01", resource: "r1"});
    });

    it("are ignored when the server would not understand them", () => {
        const criteria = readCriteria({state: "attention", actor: "robot", from: "yesterday", person: 7});

        expect(criteria).toEqual(NO_CRITERIA);
        expect(createFilter(criteria)).toEqual({});
    });
});
