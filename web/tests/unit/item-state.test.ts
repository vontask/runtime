// @vitest-environment node
import {describe, expect, it} from "vitest";

import type {Schema} from "@/api/client";
import {assessItem, describeOrigin} from "@/features/configuration/item-state";
import type {Item} from "@/features/configuration/items";
import type {Held, Layer, Provenance} from "@/features/configuration/layers";

const PATH = "config/server.yaml";

function origin(scopeId: string, details: Partial<Provenance> = {}): Provenance {
    return {scopeId, scopePath: "/", kind: "file", mandatory: false, ...details};
}

function hold(details: Partial<Held>): Held {
    return {
        key: "north",
        scopeId: "north",
        environmentId: undefined,
        kind: "file",
        path: PATH,
        entry: undefined,
        change: undefined,
        ...details,
    };
}

function build(provenance: readonly Provenance[], held: readonly Held[] = []): Item {
    return {
        key: `file:${PATH}`,
        kind: "file",
        path: PATH,
        provenance,
        held,
        file: {path: PATH, digest: "new", size: 1, executable: false, template: false, provenance: []},
        variable: undefined,
    };
}

const entry = {id: "entry"} as Schema<"Entry">;
const change = {id: "change", delete: false} as Schema<"Change">;

describe("the state of a configuration item", () => {
    it("tells what is inherited from what is set or overridden here", () => {
        expect(assessItem(build([origin("games")]), "north").standing).toBe("inherited");
        expect(assessItem(build([origin("north")]), "north").standing).toBe("own");

        expect(assessItem(build([origin("games"), origin("north", {kind: "patch"})]), "north").standing)
            .toBe("override");

        expect(assessItem(build([origin("games"), origin("north", {kind: "exclusion"})]), "north").standing)
            .toBe("excluded");

        expect(assessItem(build([]), "north").standing).toBeUndefined();
    });

    it("names what a draft does to it", () => {
        expect(assessItem(build([origin("north")]), "north").draft).toBeUndefined();
        expect(assessItem(build([origin("north")], [hold({change})]), "north").draft).toBe("added");
        expect(assessItem(build([origin("north")], [hold({entry, change})]), "north").draft).toBe("changed");

        expect(assessItem(build([], [hold({entry, change: {...change, delete: true}})]), "north").draft)
            .toBe("removed");

        expect(assessItem(build([origin("games", {changeId: "change"})]), "north").draft).toBe("changed");
    });

    it("compares a published file with the release that runs, but not a drafted one", () => {
        const item = build([origin("north")]);

        expect(assessItem(item, "north").deployed).toBeUndefined();
        expect(assessItem(item, "north", new Map([[PATH, "new"]])).deployed).toBe(true);
        expect(assessItem(item, "north", new Map([[PATH, "old"]])).deployed).toBe(false);
        expect(assessItem(item, "north", new Map()).deployed).toBe(false);
        expect(assessItem(build([origin("north")], [hold({change})]), "north", new Map()).deployed).toBeUndefined();
    });

    it("reports a lock only where somebody above set it", () => {
        expect(assessItem(build([origin("games", {mandatory: true})]), "north").mandatory).toBe(true);
        expect(assessItem(build([origin("north", {mandatory: true})]), "north").mandatory).toBe(false);
    });
});

it("describes in one line where an item comes from", () => {
    const layers = ["Game servers", "Northreach"].map((name, index) => ({
        key: `${index === 0 ? "games" : "north"}/`,
        node: {scope: {kind: "group", name}},
        environment: undefined,
        here: index === 1,
    })) as unknown as readonly Layer[];

    expect(describeOrigin([origin("games"), origin("north", {kind: "patch"})], layers, "Tidewater"))
        .toBe("Set in Game servers, then changed in Northreach");

    expect(describeOrigin([origin("games"), origin("north")], layers, "Tidewater"))
        .toBe("Set in Game servers, then replaced in Northreach");

    expect(describeOrigin([], layers, "Tidewater")).toBe("Not set anywhere yet");
});
