// @vitest-environment node
import {describe, expect, it} from "vitest";

import type {Scope} from "@/api/access";
import {describeCover} from "@/features/scopes/archive-dialogs";
import {findBlocker, findUsed, listArchives} from "@/features/scopes/former";

function former(id: string, parentId: string, archivedWith: string, rest: Partial<Scope> = {}): [string, Scope] {
    return [id, {
        id, parentId, archivedWith,
        kind: "group",
        slug: id,
        name: id,
        path: `games/${id}`,
        includes: false,
        createdAt: "2026-11-01T00:00:00Z",
        archivedAt: "2026-12-01T00:00:00Z",
        ...rest,
    }];
}

const scopes = new Map([
    former("winter", "games", "winter"),
    former("inner", "winter", "winter"),
    former("arena", "inner", "arena", {kind: "application"}),
    former("gone", "games", "gone", {deletedAt: "2026-12-02T00:00:00Z"}),
]);

describe("the archive", () => {
    it("lists what was archived itself, and nothing that was archived with it or deleted", () => {
        expect(listArchives(scopes).map(({id}) => id)).toEqual(["arena", "winter"]);
    });

    it("names the group that has to be restored first", () => {
        expect(findBlocker(scopes, scopes.get("arena")!)?.id).toBe("winter");
        expect(findBlocker(scopes, scopes.get("winter")!)).toBeUndefined();
    });

    it("decides access by the nearest scope in use", () => {
        const known = (id: string): boolean => id === "games";

        expect(findUsed(scopes, known, "arena")).toBe("games");
        expect(findUsed(scopes, known, "games")).toBe("games");
        expect(findUsed(scopes, known, "hidden")).toBeUndefined();
    });

    it("counts what lives in a group, without the group", () => {
        const group: Scope = scopes.get("winter")!;
        const counts = {instances: 0, violations: []};

        expect(describeCover(group, {...counts, groups: 2, applications: 3})).toBe("1 group and 3 applications");
        expect(describeCover(group, {...counts, groups: 1, applications: 0})).toBeUndefined();

        expect(describeCover({...group, kind: "application"}, {...counts, groups: 0, applications: 1}))
            .toBeUndefined();
    });
});
