// @vitest-environment node
import {describe, expect, it} from "vitest";

import {buildTree} from "@/api/access";
import type {Schema} from "@/api/client";
import type {Environment} from "@/app/workspace";
import {buildItems} from "@/features/configuration/items";
import {drawStrata, listLayers, mergeHeld, nameLayer, type Provenance} from "@/features/configuration/layers";

import {scopes} from "./build";

const production = {id: "production", name: "Production", slug: "production"} as Environment;
const north = buildTree(scopes).nodes.get("north")!;

function entry(path: string, details: Partial<Schema<"Entry">> = {}): Schema<"Entry"> {
    const base = {id: path, scopeId: "north", kind: "file", path, deleted: false, mandatory: false, revision: 1};

    return {...base, ...details} as Schema<"Entry">;
}

function change(path: string, details: Partial<Schema<"Change">> = {}): Schema<"Change"> {
    const base = {id: `c-${path}`, scopeId: "north", kind: "file", path, delete: false, mandatory: false};

    return {...base, ...details} as Schema<"Change">;
}

describe("layers", () => {
    const layers = listLayers(north, production);

    it("places each scope's environment layer straight after the scope", () => {
        expect(layers.map(layer => nameLayer(layer, "Tidewater"))).toEqual([
            "Tidewater", "Tidewater in Production",
            "Games", "Games in Production",
            "Survival", "Survival in Production",
            "North", "North in Production",
        ]);
    });

    it("marks the deciding layer apart from those it overrides", () => {
        const provenance = [{scopeId: "root"}, {scopeId: "north", environmentId: "production"}] as Provenance[];
        const strata = drawStrata(layers, provenance, "Tidewater");

        expect(strata.filter(item => item.state !== "absent")).toMatchObject([
            {label: "Tidewater", state: "adds", here: false},
            {label: "North in Production", state: "wins", here: true},
        ]);
    });
});

describe("held entries", () => {
    it("joins a drafted change to its entry and ignores deleted entries and other scopes", () => {
        const held = mergeHeld(
            "north",
            [entry("a.yaml"), entry("gone.yaml", {deleted: true})],
            [change("a.yaml", {delete: true}), change("b.yaml"), change("c.yaml", {scopeId: "web"})],
        );

        expect(held.map(({path, entry: base, change: drafted}) => [path, base?.id, drafted?.id])).toEqual([
            ["a.yaml", "a.yaml", "c-a.yaml"],
            ["b.yaml", undefined, "c-b.yaml"],
        ]);
    });

    it("keeps an environment entry apart from the general one", () => {
        expect(mergeHeld("north", [entry("a"), entry("a", {environmentId: "production"})], [])).toHaveLength(2);
    });
});

it("lists an exclusion that the effective result no longer shows", () => {
    const held = mergeHeld("north", [entry("old.txt", {kind: "exclusion"}), entry("a.yaml", {kind: "patch"})], []);

    const effective = {
        files: [{path: "a.yaml", provenance: [{scopeId: "root"}]}],
        variables: [],
        workloadProvenance: [],
    } as unknown as Schema<"Effective">;

    expect(buildItems(held, effective).map(item => [item.key, item.held.length, item.file !== undefined])).toEqual([
        ["file:a.yaml", 1, true],
        ["file:old.txt", 1, false],
    ]);
});
