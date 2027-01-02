// @vitest-environment node
import {describe, expect, it} from "vitest";

import {buildTree} from "@/api/access";
import type {Schema} from "@/api/client";
import type {Operation} from "@/features/configuration/patch-path";
import {describeEffect, groupChanges, joinActions, listActions, nameInstances} from "@/features/loop/loop-actions";
import {explainKeys, findFormer, findValue, joinKey, readOperations} from "@/features/loop/change-keys";
import {describePlace, explainEvidence} from "@/features/loop/finding-text";
import {describeLive} from "@/features/loop/live-text";
import {
    assessState,
    describeEvent,
    describeForm,
    explainState,
    isBinary,
    readView,
    type LiveChange,
} from "@/features/loop/loop-text";
import {concernsPlace, writeCount} from "@/features/loop/loop-use";
import {parseSource, restoreGuards} from "@/features/loop/source-values";

import {scopes} from "./build";

function change(id: string, changes: Partial<LiveChange> = {}): LiveChange {
    return {
        id,
        applicationId: "north",
        environmentId: "production",
        instanceId: id,
        instanceName: `north-${id}`,
        path: "config/server.yaml",
        form: "patch",
        state: "held",
        ...changes,
    } as LiveChange;
}

const anyone = (): boolean => true;

describe("decisions about a live change", () => {
    it("are all offered while it waits for a person", () => {
        expect(listActions(change("1"), anyone)).toEqual(["publish", "propose", "restore", "keep", "retry"]);
    });

    it("need the permissions of the application, and publishing its own", () => {
        expect(listActions(change("1"), () => false)).toEqual([]);

        expect(listActions(change("1"), (permission, place) => permission === "config.write"
            && place.scopeId === "north"
            && place.environmentId === "production")).toEqual(["propose", "restore", "keep", "retry"]);
    });

    it("never offer to publish content that Loop cannot use or did not receive", () => {
        const barriers = ["credential", "validation_failed", "upload_pending", "credentials_detected", "overridden"];

        for (const reason of barriers) {
            expect(listActions(change("1", {reason}), anyone)).toEqual(["restore", "keep", "retry"]);
        }

        expect(listActions(change("1", {form: "withheld", state: "withheld"}), anyone)).toEqual(["restore", "keep"]);
    });

    it("touch no running file while Loop is suspended", () => {
        expect(listActions(change("1", {reason: "suspended"}), anyone)).toEqual(["keep"]);
    });

    it("end once the change has an outcome", () => {
        for (const state of ["published", "restored", "superseded", "proposed"] as const) {
            expect(listActions(change("1", {state}), anyone)).toEqual([]);
        }
    });

    it("join what at least one chosen change allows, in the usual order", () => {
        const chosen = [change("1", {reason: "suspended"}), change("2", {form: "withheld", state: "withheld"})];

        expect(joinActions(chosen, anyone)).toEqual(["restore", "keep"]);
    });

    it("say that publishing a missing file removes it elsewhere, and which side wins a conflict", () => {
        expect(describeEffect("publish", [change("1", {form: "missing"})]).file)
            .toContain("removes it from the others");

        // A mixed selection cannot promise either.
        expect(describeEffect("publish", [change("1", {form: "missing"}), change("2")]).file)
            .toBe(describeEffect("publish", [change("2")]).file);

        expect(describeEffect("propose", [change("1", {reason: "source_changed"})]).configuration)
            .toContain("the machine’s value wins");

        expect(describeEffect("keep", [change("1", {reason: "source_changed"})]).configuration)
            .not.toContain("wins");
    });
});

describe("a binary under a new name", () => {
    const upgraded: LiveChange = change("1", {
        path: "plugins/maps-1.0.jar",
        form: "missing",
        successor: {path: "plugins/maps-1.1.jar", digest: "b", size: 4},
    });

    it("is listed as a replacement instead of a missing file", () => {
        expect(describeForm(upgraded)).toBe("Replaced by maps-1.1.jar");
        expect(isBinary(upgraded)).toBe(true);
        expect(isBinary(change("2", {form: "missing"}))).toBe(false);
    });

    it("says that both files change, and that restoring leaves the new one", () => {
        expect(describeEffect("propose", [upgraded]).configuration).toContain("adds the new version");
        expect(describeEffect("restore", [upgraded]).file).toContain("stays outside the configuration");
    });
});

describe("the same edit on several instances", () => {
    it("is listed once, and different content separately", () => {
        const groups = groupChanges([
            change("1", {instances: ["2", "3"]}),
            change("4"),
            change("2", {instances: ["1", "3"]}),
            change("5", {instances: ["1"], path: "other.yaml"}),
        ]);

        expect(groups.map(({change: {id}, peers}) => [id, peers.map(peer => peer.id)]))
            .toEqual([["1", ["2"]], ["4", []], ["5", []]]);

        // The third instance is on another page of the list.
        expect(groups.map(nameInstances)).toEqual([
            "north-1 and 2 other instances", "north-4", "north-5 and 1 other instance",
        ]);
    });
});

describe("the keys of a live change", () => {
    const operation = (op: string, path: readonly string[], rest: object = {}): Operation =>
        ({op, path, ...rest}) as unknown as Operation;

    it("tell a new setting from one that is removed and one that returns to what is inherited", () => {
        const own = [operation("set", ["limit"], {value: 80, expect: 50})];

        const keys = explainKeys([
            operation("set", ["limit"], {value: 50, expect: 80}),
            operation("set", ["motd"], {value: "Hi", expectAbsent: true}),
            operation("remove", ["debug"], {expect: true}),
            operation("append", ["worlds"], {value: "nether"}),
        ], own);

        expect(keys.map(({path, effect}) => [path, effect])).toEqual([
            ["limit", "inherits"], ["motd", "sets"], ["debug", "removes"], ["worlds", "appends"],
        ]);

        expect(keys[0]).toMatchObject({
            inherited: {kind: "value", value: 50},
            former: {kind: "value", value: 80},
            current: {kind: "value", value: 50},
        });
    });

    it("do not guess an inherited value beneath a larger setting", () => {
        const [key] = explainKeys(
            [operation("set", ["limits", "players"], {value: 90, expect: 80})],
            [operation("set", ["limits"], {value: {players: 80}, expect: {players: 50}})],
        );

        expect(key?.inherited).toEqual({kind: "unknown"});
        expect(key?.effect).toBe("sets");
    });

    it("keep null, a missing key, and an unknown value apart", () => {
        const operations = [
            operation("set", ["a"], {value: null, expectAbsent: true}),
            operation("remove", ["b"]),
        ];

        expect(findValue(operations, "a")).toEqual({kind: "value", value: null});
        expect(findFormer(operations, "a")).toEqual({kind: "absent"});
        expect(findValue(operations, "b")).toEqual({kind: "absent"});
        expect(findFormer(operations, "b")).toEqual({kind: "unknown"});
        expect(findValue(operations, "c")).toEqual({kind: "unknown"});
        expect(joinKey(operation("set", ["a", "b"]))).toBe("a.b");
    });

    it("take the released value from the source, because the server stores none", async () => {
        const source = await parseSource("a.yaml", "title: ${name}\nlimits:\n  players: 50\n  note: null\nlist: [1]\n");

        const [title, players, note, fresh, item] = restoreGuards([
            operation("set", ["title"], {value: "Harbour"}),
            operation("remove", ["limits", "players"]),
            operation("set", ["limits", "note"], {value: "x"}),
            operation("set", ["limits", "toString"], {value: 1}),
            operation("set", ["list", "0"], {value: 2}),
        ], source);

        expect(title?.expect).toBe("${name}");
        expect(players?.expect).toBe(50);
        expect(note).toMatchObject({expect: null});
        expect(fresh?.expectAbsent).toBe(true);
        expect(item).not.toHaveProperty("expect");
        expect(item).not.toHaveProperty("expectAbsent");
    });

    it("stay without released values where the source cannot be read", async () => {
        expect(await parseSource("a.yaml", "a: [")).toBeUndefined();
        expect(await parseSource("a.json", "{\"a\": 1}")).toEqual({a: 1});
        expect(await parseSource("a.toml", "a = 1")).toBeUndefined();

        const operations = [operation("set", ["a"], {value: 1})];

        expect(restoreGuards(operations, undefined)).toBe(operations);
    });

    it("are empty for a change without a patch", () => {
        expect(readOperations(undefined)).toEqual([]);
        expect(readOperations({operations: "no"} as never)).toEqual([]);
    });
});

describe("the application of published changes", () => {
    it("needs nobody while it is current or under way", () => {
        expect(describeLive({state: "current"} as never)).toEqual({label: "Newest revision in place", tone: "settled"});
        expect(describeLive({state: "applying"} as never).step).toBeUndefined();
    });

    it("names the next step for a known obstacle", () => {
        const text = describeLive({state: "waiting", code: "approval_required", message: "Two approvals"} as never);

        expect(text.step?.page).toBe("deployment");
        expect(text.reason).toBe("A policy asks for approval before anything is deployed here.");
    });

    it("repeats the server where it names the instance", () => {
        expect(describeLive({state: "waiting", code: "instance_unavailable", message: "north-2 is stopped."} as never)
            .reason).toBe("north-2 is stopped.");
    });

    it("repeats the server for a refusal that this version does not know", () => {
        expect(describeLive({state: "blocked", code: "new_gate", message: "Outside the window."} as never))
            .toMatchObject({label: "Refused by a policy", reason: "Outside the window."});
    });
});

describe("the words for live changes", () => {
    it("fall back to the message for an unknown reason, and to the state without one", () => {
        expect(explainState({state: "held", reason: "churn", message: "x"})).toContain("changed so often");
        expect(explainState({state: "held", reason: "later", message: "Later."})).toBe("Later.");
        expect(explainState({state: "conflict"})).toContain("a person has to choose one");
    });

    it("cover events of an application and states that a newer server adds", () => {
        expect(describeEvent({state: "suspended", at: ""} as never).label).toBe("Live changes paused");
        expect(describeEvent({state: "future", at: ""} as never)).toMatchObject({label: "future", detail: ""});
    });

    it("ignore an unknown filter in the address", () => {
        expect(readView("settled")).toBe("settled");
        expect(readView("toString")).toBe("decide");
    });

    it("place a finding by key, by line, or as the whole file", () => {
        expect(describePlace({key: ["database", "password"], line: 4})).toBe("database.password");
        expect(describePlace({key: [], line: 4})).toBe("Line 4");
        expect(describePlace({})).toBe("The whole file");
        expect(explainEvidence("future")).toBe("Detection took it for a credential.");
    });

    it("stop counting where the server stops", () => {
        expect(writeCount({count: 7, partial: false})).toBe("7");
        expect(writeCount({count: 7, partial: true})).toBe("99+");
    });
});

describe("whether Loop concerns a place", () => {
    const tree = buildTree(scopes);

    const policy = (changes: object): Schema<"Policy"> =>
        ({id: "p", kind: "loop", scopeId: "games", ...changes}) as Schema<"Policy">;

    it("follows policies above and below, but only one of its own environment", () => {
        const node = tree.root;
        const north = node?.children[0]?.children.find(({scope: {id}}) => id === "survival")?.children[0];
        const web = node?.children.find(({scope: {id}}) => id === "web");

        expect(north?.scope.id).toBe("north");
        expect(concernsPlace(policy({}), {node: north})).toBe(true);
        expect(concernsPlace(policy({}), {node})).toBe(true);
        expect(concernsPlace(policy({}), {node: web})).toBe(false);

        expect(concernsPlace(policy({environmentId: "staging"}), {node: north, environmentId: "production"}))
            .toBe(false);

        expect(concernsPlace(policy({instanceId: "i2"}), {node: north, instanceId: "i1"})).toBe(false);
        expect(concernsPlace(policy({kind: "detection"}), {node: north})).toBe(false);
    });
});

it("keeps the warning for edits that wait for a person", () => {
    expect(assessState({state: "conflict"})).toBe("failed");
    expect(assessState({state: "held", reason: "credentials_detected"})).toBe("warning");
    expect(assessState({state: "held", reason: "upload_pending"})).toBe("waiting");
});
