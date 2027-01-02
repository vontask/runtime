// @vitest-environment node
import {describe, expect, it} from "vitest";

import {buildTree, checkAccess, holdsAnywhere, indexAccess, reachesIncluded, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {resolveResources} from "@/api/feed";
import {buildRows, listWanted} from "@/app/scope-rows";
import type {Workspace} from "@/app/workspace";
import {assessOperation, describeSelection} from "@/features/bulk/bulk-text";
import {describeEffects, describeHome, describeRule, parseLabels, writeLabels} from "@/features/groups/group-text";
import {listHomes} from "@/features/groups/home-dialog";
import {listReceivers} from "@/features/groups/include-dialog";
import {resolvePlacement} from "@/features/scopes/scope-actions";
import {findArea, pickTab, pickView} from "@/features/scopes/scope-view";

import {scope, scopes} from "./build";

const plain = buildTree(scopes);

/** The usual tree, in which a group at the root also includes the survival group and an unseen application. */
const tree = buildTree([...scopes, {...scope("event", "group", "root"), includes: true}]);

const GAMES = {id: "games", kind: "group", name: "Games", path: "/games"} as const;

function member(id: string, kind: Schema<"GroupMember">["kind"]): Schema<"GroupMember"> {
    return {
        id,
        kind,
        relation: "included",
        name: id,
        home: GAMES,
        instances: 1,
        waiting: 0,
        expandable: kind === "group",
    };
}

const entries = new Map([
    ["event", [member("survival", "group"), member("hidden", "application"), member("i", "instance")]],
]);

function outline(opened: readonly string[] = [], closed: readonly string[] = []): readonly string[] {
    return buildRows(tree, {closed: new Set(closed), opened: new Set(opened), entries})
        .map(({key, depth, home}) => `${"  ".repeat(depth)}${key}${home === undefined ? "" : ` (in ${home.name})`}`);
}

function find(id: string): ScopeNode {
    return tree.nodes.get(id)!;
}

describe("the tree", () => {
    it("looks as it always did while nothing is included, and asks for nothing", () => {
        const state = {closed: new Set<string>(), opened: new Set<string>()};

        expect(listWanted(plain, state)).toEqual([]);

        expect(buildRows(plain, {...state, entries: new Map()}).map(row => row.key))
            .toEqual(["root", "games", "survival", "north", "arena", "web"]);
    });

    it("shows something included again beneath its group, closed, with its home", () => {
        expect(outline(["event+survival"], ["games"])).toEqual([
            "root",
            "  event",
            "    event+survival (in Games)",
            "      event+survival+north",
            "    event+hidden (in Games)",
            "  games",
            "  web",
        ]);

        expect(outline([], ["games"])).not.toContain("      event+survival+north");
    });

    it("asks only for the members of groups that are open", () => {
        expect(listWanted(tree, {closed: new Set(), opened: new Set()})).toEqual(["event"]);
        expect(listWanted(tree, {closed: new Set(["event"]), opened: new Set()})).toEqual([]);
        expect(listWanted(tree, {closed: new Set(["event"]), opened: new Set(["event+survival"])})).toEqual([]);
        expect(listWanted(tree, {closed: new Set(["event"]), opened: new Set(["event+unseen"])})).toEqual(["unseen"]);
    });
});

describe("where something can go", () => {
    const workspace = {tree, can: () => true} as unknown as Workspace;
    const manager = {tree, can: (permission: string) => permission === "group.manage"} as unknown as Workspace;

    it("never offers its home, itself, or what it contains", () => {
        expect(listReceivers(workspace, find("survival")).map(node => node.scope.id)).toEqual(["event"]);
        expect(listReceivers(workspace, find("arena")).map(node => node.scope.id)).toEqual(["survival", "event"]);

        expect(listHomes(workspace, find("games")).map(node => node.scope.id)).toEqual(["event"]);
        expect(listHomes(workspace, find("arena")).map(node => node.scope.id)).toEqual(["root", "survival", "event"]);
    });

    it("asks which of two things a drop means, as far as both are allowed", () => {
        expect(resolvePlacement(workspace, find("arena"), find("event"))).toEqual({include: true, move: true});
        expect(resolvePlacement(manager, find("arena"), find("event"))).toEqual({include: true, move: false});
        expect(resolvePlacement(workspace, find("arena"), find("root"))).toEqual({include: false, move: true});

        expect(resolvePlacement(workspace, find("arena"), find("games"))).toBeUndefined();
        expect(resolvePlacement(workspace, find("arena"), find("web"))).toBeUndefined();
        expect(resolvePlacement(workspace, find("games"), find("survival"))).toBeUndefined();
        expect(resolvePlacement(manager, find("arena"), find("root"))).toBeUndefined();
    });
});

it("gives a scope only the pages it has", () => {
    expect(pickView("instances", "group")).toBe("instances");
    expect(pickView("instances", "root")).toBe("state");
    expect(pickView("releases", "group")).toBe("state");
    expect(pickView("releases", "application")).toBe("releases");
    expect(pickView("elsewhere", "group")).toBe("state");
    expect(pickView("activity", "group")).toBe("activity");
    expect(pickView("activity", "application")).toBe("activity");
    expect(pickView("activity", "root")).toBe("state");
});

it("sends the old pages of the workspace to the areas that replaced them", () => {
    expect(findArea("instances")).toBe("/$workspace/instances");
    expect(findArea("monitoring")).toBe("/$workspace/monitoring");
    expect(findArea("loop")).toBe("/$workspace/loop");
    expect(findArea("activity")).toBe("/$workspace/activity");
    expect(findArea("policies")).toBeUndefined();
    expect(findArea("state")).toBeUndefined();
});

it("marks the tab that a page without one of its own belongs to", () => {
    expect(pickTab("monitoring", "application")).toBe("state");
    expect(pickTab("monitoring", "group")).toBe("instances");
    expect(pickTab("policies", "application")).toBe("settings");
    expect(pickTab("releases", "application")).toBe("releases");
});

it("knows whether anything beneath a group is included", () => {
    expect(reachesIncluded(find("event"))).toBe(true);
    expect(reachesIncluded(tree.root!)).toBe(true);
    expect(reachesIncluded(find("games"))).toBe(false);
});

it("counts access to one instance as holding a permission, but not for its application", () => {
    const instances = indexAccess([{instanceId: "i1", permissions: ["console.read"]}]);

    expect(holdsAnywhere([], instances, "console.read")).toBe(true);
    expect(holdsAnywhere([], instances, "file.read")).toBe(false);
    expect(checkAccess([], tree, "console.read", {scopeId: "arena"})).toBe(false);
});

describe("texts", () => {
    it("say where something lives, even when that is hidden", () => {
        expect(describeHome(GAMES, "Tidewater")).toBe("Belongs to Games");
        expect(describeHome({...GAMES, kind: "root"}, "Tidewater")).toBe("Belongs to Tidewater");
        expect(describeHome(undefined, "Tidewater")).toBe("Belongs to a group you cannot see");
    });

    it("read a rule as one sentence", () => {
        const names = {
            nameApplication: (id: string) => ({arena: "Arena"})[id],
            nameEnvironment: (id: string) => ({p: "Production", s: "Staging"})[id],
        };

        expect(describeRule({
            applicationIds: ["arena", "x"],
            environmentIds: ["p", "s"],
            providers: ["docker"],
            labels: {region: "eu", tier: "gold"},
        }, names)).toBe("of Arena or 1 application you cannot see in Production or Staging on docker labelled "
            + "region=eu and tier=gold");
    });

    it("name every effect of a change on a grant", () => {
        const grant = {
            grantId: "g",
            scope: GAMES,
            subject: {kind: "user", id: "u", name: "Mira"},
            role: "operator",
            included: "approval",
            whole: 2,
            approved: 0,
            waiting: 1,
            ending: 3,
        } as const;

        expect(describeEffects(grant)).toEqual([
            "receives the whole operator role on 2 instances",
            "waits for approval on 1 included instance",
            "loses access to 3 instances",
        ]);
    });

    it("read labels as they were written, and refuse a line without a key", () => {
        expect(parseLabels(writeLabels({region: "eu", note: "a=b"}))).toEqual({region: "eu", note: "a=b"});
        expect(parseLabels(" region = eu \n\n")).toEqual({region: "eu"});
        expect(parseLabels("region")).toBeUndefined();
        expect(parseLabels("=eu")).toBeUndefined();
    });

    it("say why a bulk operation paused, and what it was for", () => {
        const operation = {state: "paused", code: "failure_limit", counts: {failed: 4, refused: 0}};

        expect(assessOperation(operation as Schema<"BulkOperation">).label).toBe("Paused after too many failures");

        expect(assessOperation({...operation, state: "finished"} as Schema<"BulkOperation">))
            .toEqual({tone: "failed", label: "Finished with failures"});

        expect(describeSelection({names: [], instances: 0})).toBe("The whole workspace");
        expect(describeSelection({names: ["Games"], instances: 2})).toBe("Games and 2 chosen instances");
    });
});

it("refreshes groups when their members change, and not whenever an instance reports", () => {
    expect(resolveResources("group.updated")).toEqual(expect.arrayContaining(["group", "scope", "instance_access"]));
    expect(resolveResources("scope.moved")).toContain("group");
    expect(resolveResources("instance.labelled")).toContain("group");
    expect(resolveResources("instance.updated")).not.toContain("group");
    expect(resolveResources("bulk_operation.progressed")).toEqual(["bulk_operation"]);
    expect(resolveResources("instance_access.approved")).toContain("grant");
});
