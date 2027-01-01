// @vitest-environment node
import {describe, expect, it} from "vitest";

import {ApiError} from "@/api/client";
import {parseDefinition, STARTER} from "@/features/templates/template-definition";
import {explainSession} from "@/features/sessions/session-text";
import {explainCode} from "@/features/transfers/transfer-text";

describe("protected paths in template definitions", () => {
    it("accepts explicit protected patterns alongside the other parts", () => {
        const definition = {
            workload: {image: "example/app:1"},
            protected: [{path: "secret/*.pem"}, {volume: "worlds", path: "level.dat"}],
        };

        expect(parseDefinition(JSON.stringify(definition))).toEqual(definition);
        expect(parseDefinition(JSON.stringify(STARTER))).toEqual(STARTER);
    });

    it.each([
        "{\"protected\": \"secret\"}",
        "{\"protected\": [1]}",
        "{\"protected\": [{\"path\": \"a\"}], \"unknown\": 1}",
    ])("refuses malformed protected declarations in %s", text => {
        expect(parseDefinition(text)).toBeTypeOf("string");
    });
});

describe("protection refusals read clearly", () => {
    it("explains path_protected for sessions and transfers", () => {
        const error = new ApiError("path_protected", "The path is protected by policy 1.", 403);

        expect(explainSession(error)).toMatchObject({title: "This path is protected"});
        expect(explainSession(error).detail).toContain("administrator");
        expect(explainCode("path_protected")).toContain("administrator");
    });
});
