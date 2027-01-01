// @vitest-environment node
import {describe, expect, it} from "vitest";

import type {Schema} from "@/api/client";
import {
    describeMembership,
    describeReason,
    joiningPermissions,
    targetLabel,
    waitingReason,
} from "@/features/access/access-text";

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

    it("joins permissions or says there are none", () => {
        expect(joiningPermissions(["config.read", "instance.read"])).toBe("config.read, instance.read");
        expect(joiningPermissions([])).toBe("No effective permissions");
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

    it("describes membership along a path with its cause", () => {
        expect(describeMembership({
            scope: {id: "n", kind: "application", name: "Northreach", path: "/games/northreach"},
            cause: "home",
            path: [
                {id: "r", kind: "root", name: "Tidewater", path: "/"},
                {id: "g", kind: "group", name: "Games", path: "/games"},
                {id: "n", kind: "application", name: "Northreach", path: "/games/northreach"},
            ],
        })).toBe("workspace root → Games → Northreach (home)");
    });

    it("recognises waiting and rejected reasons", () => {
        expect(waitingReason(reason({effect: "effective"}))).toBe(false);
        expect(waitingReason(reason({effect: "waiting"}))).toBe(true);
        expect(waitingReason(reason({effect: "rejected"}))).toBe(true);
    });
});
