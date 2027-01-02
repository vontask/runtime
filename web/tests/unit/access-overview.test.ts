// @vitest-environment node
import {describe, expect, it} from "vitest";

import type {Schema} from "@/api/client";
import {describeReason, targetLabel} from "@/features/access/access-text";

const scope = {id: "s1", kind: "group", name: "Games", path: "/games"} as const;

function reason(update: Partial<Schema<"AccessReason">> = {}): Schema<"AccessReason"> {
    return {
        grantId: "g1",
        role: "operator",
        origin: "direct",
        state: "approved",
        effect: "effective",
        permissions: ["instance.read"],
        home: false,
        ...update,
    };
}

describe("access text", () => {
    it("names a target by its path or name", () => {
        expect(targetLabel({
            kind: "scope", id: "s1", name: "Games", path: "/games", scopeKind: "group",
        })).toBe("/games");

        expect(targetLabel({kind: "instance", id: "i1", name: "northreach-production-1"}))
            .toBe("northreach-production-1");
    });

    it("explains direct, mapped, waiting, and included effects", () => {
        expect(describeReason(reason({scope}))).toBe("Operator on /games, direct, takes effect");

        expect(describeReason(reason({
            role: "custom",
            roleName: "Release manager",
            origin: "mapped",
            scope: {id: "r", kind: "root", name: "Root", path: "/"},
        }))).toBe("Release manager at the workspace root, from an identity provider's group, takes effect");

        expect(describeReason(reason({
            state: "waiting",
            effect: "waiting",
            included: "approval",
            scope,
        }))).toBe("Operator on /games, direct, waits for approval (approval for included members)");

        expect(describeReason(reason({role: "viewer", effect: "no_effect", scope, included: "none"})))
            .toBe("Viewer on /games, direct, has no effect");
    });
});
