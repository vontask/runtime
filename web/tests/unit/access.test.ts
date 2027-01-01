// @vitest-environment node
import {describe, expect, it} from "vitest";

import {buildTree, checkAccess, listApplications, traceLineage, type Grants} from "@/api/access";

import {scopes} from "./build";

const tree = buildTree(scopes);

function grant(scopeId: string, permissions: readonly string[], environmentId?: string): Grants {
    return [{scopeId, permissions, ...(environmentId === undefined ? {} : {environmentId})}] as unknown as Grants;
}

it("builds the hierarchy with groups before applications", () => {
    expect(tree.root?.children.map(node => node.scope.id)).toEqual(["games", "web"]);

    expect(traceLineage(tree.nodes.get("north")).map(node => node.scope.id))
        .toEqual(["root", "games", "survival", "north"]);

    expect(listApplications(tree.nodes.get("games")).map(node => node.scope.id)).toEqual(["north", "arena"]);
});

describe("checkAccess", () => {
    it("inherits downwards only", () => {
        const grants = grant("games", ["config.write"]);

        expect(checkAccess(grants, tree, "config.write", {scopeId: "north"})).toBe(true);
        expect(checkAccess(grants, tree, "config.write", {scopeId: "web"})).toBe(false);
        expect(checkAccess(grants, tree, "config.write")).toBe(false);
        expect(checkAccess(grants, tree, "config.publish", {scopeId: "north"})).toBe(false);
    });

    it("does not let one environment stand for all of them", () => {
        const grants = grant("root", ["config.write"], "staging");

        expect(checkAccess(grants, tree, "config.write", {scopeId: "north", environmentId: "staging"})).toBe(true);
        expect(checkAccess(grants, tree, "config.write", {scopeId: "north", environmentId: "production"})).toBe(false);
        expect(checkAccess(grants, tree, "config.write", {scopeId: "north"})).toBe(false);
    });

    it("refuses a scope that is not in the tree", () => {
        expect(checkAccess(grant("root", ["config.write"]), tree, "config.write", {scopeId: "gone"})).toBe(false);
    });
});
