// @vitest-environment node
import {describe, expect, it} from "vitest";

import {buildTree} from "@/api/access";
import type {Schema} from "@/api/client";
import type {Environment} from "@/app/workspace";
import {listLayers} from "@/features/configuration/layers";
import {describeCrash} from "@/features/configuration/workload-crash";
import {readDrafts, writeDrafts, type WorkloadDrafts} from "@/features/configuration/workload-drafts";
import {
    findOrigin,
    listContributions,
    mergeFields,
    resolveWorkload,
    type Contribution,
    type Fields,
} from "@/features/configuration/workload-layers";
import {
    parseCores,
    parseCount,
    parsePeriod,
    parseSize,
    writeCores,
    writePeriod,
    writeSize,
} from "@/features/configuration/workload-values";
import {describeSize} from "@/features/fleet/retained-page";
import {describeExit} from "@/features/sessions/exit-text";
import {checkHost, normaliseHost} from "@/features/settings/registry-host";

import {scopes} from "./build";

const MIB = 1024 ** 2;
const GIB = 1024 ** 3;

describe("values", () => {
    it.each([
        ["512 MiB", 512 * MIB], ["2gib", 2 * GIB], [" 1.5 GiB ", 1.5 * GIB], ["1 GB", 1e9], ["100 B", 100],
    ])("reads the size %s", (text, size) => expect(parseSize(text)).toBe(size));

    it.each(["", "512", "2 G", "-1 GiB", "1,5 GiB", "GiB", "99999999 TiB"])("refuses the size %j", text => {
        expect(parseSize(text)).toBeTypeOf("string");
    });

    it.each([1, 1000, 1024, 1536 * MIB, 5e9, 8 * GIB, 123_456_789])("writes %i bytes without losing any", size => {
        expect(parseSize(writeSize(size))).toBe(size);
    });

    it("reads cores as thousandths", () => {
        expect(parseCores("1.5")).toBe(1500);
        expect(parseCores("0.001")).toBe(1);
        expect(parseCores("1.2345")).toBeTypeOf("string");
        expect(parseCores("two")).toBeTypeOf("string");
        expect(writeCores(250)).toBe("0.25");
    });

    it("reads whole numbers and periods", () => {
        expect(parseCount("4096")).toBe(4096);
        expect(parseCount("1.5")).toBeTypeOf("string");
        expect(parsePeriod("10 min")).toBe(600);
        expect(parsePeriod("1.5h")).toBe(5400);
        expect(parsePeriod("10")).toBeTypeOf("string");
        expect([90, 600, 7200].map(writePeriod)).toEqual(["90 s", "10 min", "2 h"]);
    });
});

const layers: readonly Contribution[] = [
    {key: "root/", label: "Tidewater", workload: {limits: {memoryBytes: GIB, processes: 100}, volumes: [{name: "a"}]}},
    {key: "games/", label: "Games", workload: {limits: {memoryBytes: 2 * GIB, processes: null}}},
];

describe("origins", () => {
    it("combines layers as a merge patch, in which null removes and a list replaces", () => {
        expect(resolveWorkload(layers)).toEqual({limits: {memoryBytes: 2 * GIB}, volumes: [{name: "a"}]});
        expect(mergeFields({a: {b: 1}}, {a: {c: {d: null}}})).toEqual({a: {b: 1, c: {}}});
    });

    it("names the layer that decided a value, and none for one that was removed", () => {
        expect(findOrigin(layers, ["limits", "memoryBytes"])).toEqual({value: 2 * GIB, label: "Games"});
        expect(findOrigin(layers, ["volumes"])?.label).toBe("Tidewater");
        expect(findOrigin(layers, ["limits", "processes"])).toBeUndefined();
        expect(findOrigin(layers, ["crash"])).toBeUndefined();
    });

    it("follows drafts and leaves out layers that do not reach the scope", () => {
        const north = buildTree(scopes).nodes.get("north")!;
        const production = {id: "production", name: "Production"} as Environment;

        function entry(scopeId: string, details: Partial<Schema<"Entry">> = {}): Schema<"Entry"> {
            const base = {id: scopeId, scopeId, kind: "workload", path: "workload", workload: {from: scopeId}};

            return {...base, include: [], exclude: [], deleted: false, ...details} as unknown as Schema<"Entry">;
        }

        const found = listContributions({
            node: north,
            layers: listLayers(north, production),
            entries: [
                entry("root"),
                entry("games", {exclude: ["survival"]}),
                entry("survival", {include: ["north"], environmentId: "production"}),
                entry("north"),
            ],
            changes: [
                {...entry("root"), delete: true},
                {...entry("north"), delete: false, workload: {from: "draft"}},
            ] as unknown as Schema<"Change">[],
            root: "Tidewater",
        });

        expect(found.map(({label, workload}) => [label, workload["from"]])).toEqual([
            ["Survival in Production", "survival"],
            ["North", "draft"],
        ]);
    });
});

/** Reads a layer as the form does, changes it, and writes it back. */
function edit(layer: Fields, inherited: Fields, change: (drafts: WorkloadDrafts) => Partial<WorkloadDrafts>) {
    const drafts = readDrafts(layer, inherited);

    return writeDrafts(layer, {...drafts, ...change(drafts)}, inherited);
}

describe("drafts", () => {
    it.each<Fields>([
        {},
        {image: "app:1", unknown: {kept: true}},
        {limits: {memoryBytes: 512 * MIB, cpuMillis: 1500, future: 3}},
        {limits: {memoryBytes: null}},
        {volumes: [{name: "world", mount: "/data/world", sizeBytes: GIB, future: "x"}]},
        {volumes: []},
        {crash: {restarts: 3, periodSeconds: 90, ignoreClean: true}},
        {crash: null},
    ])("writes back %j unchanged", layer => {
        const inherited = {limits: {memoryBytes: GIB}, crash: {restarts: 1, periodSeconds: 60}};

        expect(edit(layer, inherited, () => ({}))).toMatchObject({layer, valid: true});
        expect(Object.keys(edit(layer, inherited, () => ({})).layer)).toEqual(Object.keys(layer));
    });

    it("writes only what the layer changes, and null for an inherited limit that it removes", () => {
        const inherited = {limits: {memoryBytes: GIB, diskBytes: GIB}};

        const {layer} = edit({}, inherited, ({limits}) => ({
            limits: {...limits, memoryBytes: "2 GiB", diskBytes: null},
        }));

        expect(layer).toEqual({limits: {memoryBytes: 2 * GIB, diskBytes: null}});

        expect(resolveWorkload([{key: "", label: "", workload: inherited}, {key: "", label: "", workload: layer}]))
            .toEqual({limits: {memoryBytes: 2 * GIB}});
    });

    it.each([
        ["memoryBytes", "1 MiB", /6 MiB/],
        ["memoryBytes", "1 GiB", /reserves 2 GiB/],
        ["memoryBytes", "0 GiB", /more than zero/],
        ["cpuMillis", "0.5", /reserves 1 core,/],
        ["cpuMillis", "0.005", /0\.01/],
        ["swapBytes", "1 GiB", /memory limit/],
        ["ioWeight", "9", /10 to 1000/],
        ["processes", "1048577", /1048576/],
        ["diskBytes", "much", /followed by a unit/],
    ] as const)("refuses %s of %s", (name, text, message) => {
        const {problems, valid} = edit(
            {},
            {resources: {memoryBytes: 2 * GIB, cpuMillis: 1000}},
            ({limits}) => ({limits: {...limits, [name]: text}}),
        );

        expect(valid).toBe(false);
        expect(problems.limits[name]).toMatch(message);
    });

    it("accepts swap beside an inherited memory limit", () => {
        expect(edit({}, {limits: {memoryBytes: GIB}}, ({limits}) => ({limits: {...limits, swapBytes: "1 GiB"}})).valid)
            .toBe(true);
    });

    it.each([
        ["World", "/data", "", "name"],
        ["-a", "/data", "", "name"],
        ["a", "data", "", "mount"],
        ["a", "/", "", "mount"],
        ["a", "/data/", "", "mount"],
        ["a", "/data/../etc", "", "mount"],
        ["a", "C:\\data", "", "mount"],
        ["a", "/srv", "", "mount"],
        ["taken", "/other", "", "name"],
        ["a", "/taken/inside", "", "mount"],
        ["a", "/data", "0 B", "size"],
        ["a", "/data", "10", "size"],
    ])("refuses a volume %s at %s with size %j", (name, mount, size, field) => {
        const taken = {key: 1, name: "taken", mount: "/taken", size: "", rest: {}};
        const row = {key: 2, name, mount, size, rest: {}};
        const {problems} = edit({}, {mount: "/srv/app"}, () => ({volumes: [taken, row]}));

        expect(Object.keys(problems.volumes)).toEqual([`2.${field}`]);
    });

    it("allows a volume inside the directory of the files", () => {
        const row = {key: 1, name: "world", mount: "/srv/app/world", size: "20 GiB", rest: {}};

        expect(edit({}, {mount: "/srv/app"}, () => ({volumes: [row]}))).toMatchObject({
            valid: true,
            layer: {volumes: [{name: "world", mount: "/srv/app/world", sizeBytes: 20 * GIB}]},
        });
    });

    it("writes a crash policy, and defaults only where they replace something inherited", () => {
        const policy = {mode: "limited", restarts: "3", period: "", ignoreClean: false} as const;

        expect(edit({}, {}, () => ({crash: policy})).layer).toEqual({crash: {restarts: 3}});

        expect(edit({}, {crash: {restarts: 1, periodSeconds: 60, ignoreClean: true}}, () => ({crash: policy})).layer)
            .toEqual({crash: {restarts: 3, periodSeconds: 600, ignoreClean: false}});

        expect(edit({}, {crash: {restarts: 1}}, () => ({crash: {...policy, mode: "always"}})).layer)
            .toEqual({crash: null});

        expect(Object.keys(edit({}, {}, () => ({
            crash: {...policy, restarts: "101", period: "25 h"},
        })).problems.crash)).toEqual(["restarts", "period"]);
    });
});

describe("texts", () => {
    it("describes crash policies", () => {
        expect(describeCrash(undefined)).toBe("Always restarted");
        expect(describeCrash({restarts: 0})).toBe("Left stopped");
        expect(describeCrash({restarts: 1})).toBe("Restarted up to 1 time within 10 min");

        expect(describeCrash({restarts: 3, periodSeconds: 90, ignoreClean: true}))
            .toBe("Restarted up to 3 times within 90 s, and left stopped after a clean exit");
    });

    it("prefers the memory limit over the signal that enforced it", () => {
        expect(describeExit({exitCode: 137, memoryExhausted: true})).toBe("Killed at its memory limit");
        expect(describeExit({exitCode: 137, memoryExhausted: false})).toContain("SIGKILL");
        expect(describeExit({exitCode: 42, memoryExhausted: false})).toBe("Exited with an error");
    });

    it("never presents a partial size as the whole", () => {
        expect(describeSize({files: false, volumes: [{name: "a", bytes: GIB}, {name: "b", bytes: GIB}]})).toBe("2 GiB");
        expect(describeSize({files: false, volumes: [{name: "a", bytes: GIB}, {name: "b"}]})).toBe("At least 1 GiB");
        expect(describeSize({files: true, volumes: [{name: "a", bytes: GIB}]})).toBe("At least 1 GiB");
        expect(describeSize({files: true, volumes: []})).toBe("Not measured");
    });
});

describe("registry hosts", () => {
    it("writes a host as the server stores it", () => {
        expect(normaliseHost(" GHCR.io ")).toBe("ghcr.io");
        expect(normaliseHost("registry-1.docker.io")).toBe("docker.io");
    });

    it.each(["ghcr.io", "localhost", "localhost:5000", "registry:5000", "10.0.0.4:5000"])("accepts %s", host => {
        expect(checkHost(host)).toBeUndefined();
    });

    it.each(["", "registry", "https://ghcr.io", "ghcr.io/team", "-a.io", "a.io:", "a b.io"])("refuses %j", host => {
        expect(checkHost(host)).toBeTypeOf("string");
    });
});
