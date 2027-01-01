// @vitest-environment node
import {describe, expect, it} from "vitest";

import {buildTree} from "../../src/api/access";
import type {Schema} from "../../src/api/client";
import {QUOTA_RESOURCES, quotaPrincipal, quotaResourceLabel, quotaValue, scopeOptions} from "../../src/features/quotas/quota-text";

const root: Schema<"Scope"> = {
    id: "root",
    kind: "root",
    slug: "root",
    name: "Tidewater",
    path: "/",
    includes: false,
    createdAt: "2026-11-30T04:00:00Z",
};

const group: Schema<"Scope"> = {
    id: "games",
    parentId: "root",
    kind: "group",
    slug: "games",
    name: "Games",
    path: "/games",
    includes: false,
    createdAt: "2026-11-30T04:00:00Z",
};

const app: Schema<"Scope"> = {
    id: "lobby",
    parentId: "games",
    kind: "application",
    slug: "lobby",
    name: "Lobby",
    path: "/games/lobby",
    includes: false,
    createdAt: "2026-11-30T04:00:00Z",
};

describe("quota text", () => {
    it("names every resource in the list", () => {
        for (const resource of QUOTA_RESOURCES) {
            expect(quotaResourceLabel(resource).length).toBeGreaterThan(0);
        }

        expect(quotaResourceLabel("backup_bytes")).toBe("Backup storage");
        expect(quotaResourceLabel("asset_bytes")).toBe("Asset storage");
    });

    it("formats counts and bytes in their unit", () => {
        expect(quotaValue("count", 12)).toBe("12");
        expect(quotaValue("bytes", 0)).toBe("0 B");
        expect(quotaValue("bytes", 5 * 1024 ** 3)).toBe("5 GiB");
    });

    it("names unscoped and named principals", () => {
        expect(quotaPrincipal(undefined, undefined, undefined)).toBe("Everyone");
        expect(quotaPrincipal("user", "user-1", "Mira Okafor")).toBe("User Mira Okafor");
        expect(quotaPrincipal("token", "token-1", "CI pipeline")).toBe("Token CI pipeline");
        expect(quotaPrincipal("user", "user-1", undefined)).toBe("User user-1");
    });

    it("orders scopes with parents before children", () => {
        const ordered = scopeOptions(buildTree([root, group, app]));

        expect(ordered.map(scope => scope.id)).toEqual(["root", "games", "lobby"]);
        expect(ordered.map(scope => scope.path)).toEqual(["/", "/games", "/games/lobby"]);
    });
});
