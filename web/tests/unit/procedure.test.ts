// @vitest-environment node
import {describe, expect, it} from "vitest";

import {
    describeProcedure,
    describeStop,
    listHidden,
    parseCommand,
    readStop,
    writeCommand,
    writeStop,
    type ProcedureDraft,
} from "@/features/configuration/procedure-drafts";
import {readDrafts, writeDrafts, type WorkloadDrafts, type WrittenLayer} from "@/features/configuration/workload-drafts";
import {mergeFields, type Fields} from "@/features/configuration/workload-layers";
import {describeProcedure as describeProcedureEvent, holdsOutput} from "@/features/fleet/event-list";

const MIB = 1024 ** 2;

const inherited: Fields = {
    mount: "/data",
    install: {
        image: "installer:1",
        script: "fetch\nunpack",
        environment: {VERSION: "1.21", BUILD: "latest"},
        limits: {memoryBytes: 512 * MIB, cpuMillis: 500},
        timeoutSeconds: 600,
    },
    upgrade: {script: "migrate", repeatable: true},
    stop: {input: "stop"},
    stopSeconds: 60,
};

/** Reads a layer as the form does, changes it, and writes it back. */
function edit(
    layer: Fields,
    base: Fields,
    change: (drafts: WorkloadDrafts) => Partial<WorkloadDrafts> = () => ({}),
): WrittenLayer {
    const drafts = readDrafts(layer, base);

    return writeDrafts(layer, {...drafts, ...change(drafts)}, base);
}

function editInstall(layer: Fields, base: Fields, change: Partial<ProcedureDraft>): WrittenLayer {
    return edit(layer, base, ({install}) => ({install: {...install, mode: "custom", ...change}}));
}

describe("procedures", () => {
    it.each<Fields>([
        {},
        {install: null, upgrade: null, stop: null},
        {install: {script: "other"}, upgrade: {repeatable: true}},
        {install: {environment: {BUILD: null, EXTRA: "a=b", LINES: "one\ntwo"}, limits: {memoryBytes: null}}},
        {install: {user: "1000", command: ["/bin/bash", "-e"], limits: {cpuMillis: 250, diskBytes: 1024 * MIB}}},
        {install: {environment: null, limits: null}, stop: {signal: "SIGINT", input: null}, stopSeconds: 90},
    ])("keeps the meaning of %j", layer => {
        const written = edit(layer, inherited);

        expect(written.valid).toBe(true);
        expect(mergeFields(inherited, written.layer)).toMatchObject(mergeFields(inherited, layer));
    });

    it("writes only what differs, and null for what it removes", () => {
        const {layer} = editInstall({}, inherited, {
            image: "",
            environment: "VERSION=1.22\nEXTRA=${port}=x",
            period: "20 min",
            memory: "",
        });

        expect(layer).toEqual({
            install: {
                image: null,
                timeoutSeconds: 1200,
                environment: {VERSION: "1.22", BUILD: null, EXTRA: "${port}=x"},
                limits: {memoryBytes: null},
            },
        });
    });

    it("says nothing about a procedure that it leaves as it is", () => {
        expect(editInstall({}, inherited, {})).toMatchObject({layer: {}, valid: true});
        expect(editInstall({install: null}, inherited, {}).layer).toEqual({});
    });

    it("removes an inherited procedure, and has nothing to remove without one", () => {
        expect(edit({}, inherited, ({upgrade}) => ({upgrade: {...upgrade, mode: "none"}})).layer)
            .toEqual({upgrade: null});

        expect(readDrafts({install: null}, {}).install.mode).toBe("inherit");
    });

    it("leaves a variable with several lines to the JSON view", () => {
        const layer = {install: {script: "x", environment: {KEY: "one\ntwo", PLAIN: "1"}}};

        expect(listHidden(layer.install)).toEqual(["KEY"]);

        expect(editInstall(layer, {mount: "/data"}, {environment: ""}).layer)
            .toEqual({install: {script: "x", environment: {KEY: "one\ntwo"}}});
    });

    it.each<readonly [Partial<ProcedureDraft>, string]>([
        [{script: " "}, "script"],
        [{script: "x".repeat(65_537)}, "script"],
        [{script: "a\0"}, "script"],
        [{script: "x", image: "two words"}, "image"],
        [{script: "x", environment: "VERSION"}, "environment"],
        [{script: "x", environment: "A=1\nA=2"}, "environment"],
        [{script: "x", period: "25 h"}, "period"],
        [{script: "x", period: "0 s"}, "period"],
        [{script: "x", period: "soon"}, "period"],
        [{script: "x", memory: "1 MiB"}, "memory"],
        [{script: "x", cpu: "0.001"}, "cpu"],
        [{script: "x", cpu: "1.2345"}, "cpu"],
        [{script: "x", cpu: "many"}, "cpu"],
        [{script: "x", user: "root"}, "user"],
        [{script: "x", user: "-1"}, "user"],
        [{script: "x", user: "1000:"}, "user"],
        [{script: "x", user: "3000000000"}, "user"],
        [{script: "x", user: "1000:1000:1000"}, "user"],
        [{script: "x", command: "'unclosed"}, "command"],
        [{script: "x", disk: "0 B"}, "disk"],
    ])("refuses %j", (change, field) => {
        const {problems, valid} = editInstall({}, {mount: "/data"}, change);

        expect(valid).toBe(false);
        expect(Object.keys(problems.install)).toEqual([field]);
    });

    it("needs a directory for the files", () => {
        expect(editInstall({}, {}, {script: "x"}).problems.install["script"]).toMatch(/mount/);
        expect(editInstall({mount: "/srv"}, {}, {script: "x"}).valid).toBe(true);
    });

    it("accepts a command in place of a script", () => {
        expect(editInstall({install: {command: ["setup"]}}, {mount: "/data"}, {}).valid).toBe(true);
    });

    it("writes the command, user, and CPU limit of a procedure", () => {
        const {layer, valid} = editInstall({}, {mount: "/data"}, {
            script: "x",
            command: "/bin/bash -e",
            user: "1000:1001",
            cpu: "0.25",
        });

        expect(valid).toBe(true);

        expect(layer).toEqual({
            install: {
                command: ["/bin/bash", "-e"],
                script: "x",
                user: "1000:1001",
                limits: {cpuMillis: 250},
            },
        });
    });

    it("writes a command that parses back to the same arguments", () => {
        const args = ["/bin/sh", "-c", "printf '%s' \"hello world\"", "", "a b"];
        const written: string = writeCommand(args);

        expect(parseCommand(written)).toEqual(args);
        expect(parseCommand("")).toEqual([]);
        expect(parseCommand("'unclosed")).toBe("Close the quote in the command.");
    });

    it("keeps the command, user, and CPU limit that a layer already writes", () => {
        const layer = {
            install: {
                script: "x",
                command: ["/bin/bash", "-e"],
                user: "1000:1001",
                limits: {cpuMillis: 250, memoryBytes: 16 * MIB},
            },
        };

        expect(editInstall(layer, {mount: "/data"}, {}).layer).toEqual(layer);
    });

    it("describes what runs", () => {
        expect(describeProcedure(inherited["install"])).toBe("A script of 2 lines in installer:1");
        expect(describeProcedure({command: ["a"]})).toBe("A command in the image of the application");
    });
});

describe("stopping", () => {
    it("replaces a console command with a signal, because only one can apply", () => {
        const draft = {...readStop(undefined, {input: "stop"}), mode: "signal", signal: "sigint"} as const;

        expect(writeStop(draft, {input: "stop"})).toEqual({value: {signal: "SIGINT", input: null}, problems: {}});
        expect(writeStop(draft, undefined).value).toEqual({signal: "SIGINT"});
    });

    it.each([
        ["signal", "INT"], ["signal", ""], ["signal", "SIG INT"], ["input", ""], ["input", "a\nb"],
        ["input", "x".repeat(1001)],
    ] as const)("refuses the %s %j", (mode, text) => {
        const draft = {mode, signal: "", input: "", [mode]: text};

        expect(Object.keys(writeStop(draft, undefined).problems)).toEqual([mode]);
    });

    it("limits the time to stop", () => {
        expect(edit({}, {}, () => ({stopSeconds: "2 min"})).layer).toEqual({stopSeconds: 120});
        expect(edit({}, {}, () => ({stopSeconds: "25 h"})).valid).toBe(false);
    });

    it("describes how an application is asked to stop", () => {
        expect(describeStop({input: "stop"})).toBe("The console command stop");
        expect(describeStop({signal: "SIGINT"})).toBe("The signal SIGINT");
        expect(describeStop({})).toBe("The stop signal of its image");
    });
});

it("tells the output of a procedure from what the agent reports", () => {
    expect(holdsOutput({stage: "install", message: "Running the installation in a container of its own."})).toBe(false);
    expect(holdsOutput({stage: "upgrade", message: "The upgrade procedure is complete."})).toBe(false);
    expect(holdsOutput({stage: "install", message: "Resolving paper.jar\n  100%"})).toBe(true);
    expect(holdsOutput({stage: "start", message: "Starting."})).toBe(false);
});

it("uses explicit procedure markers in preference to stages", () => {
    expect(holdsOutput({
        stage: "install",
        message: "Running the installation in a container of its own.",
        procedure: {name: "install", phase: "output"},
    })).toBe(true);

    expect(holdsOutput({
        stage: "anything",
        message: "Resolving paper.jar\n  100%",
        procedure: {name: "upgrade", phase: "started"},
    })).toBe(false);

    expect(holdsOutput({stage: "hook", message: "output"})).toBe(false);
    expect(describeProcedureEvent({name: "install", phase: "started"})).toBe("install procedure started");
    expect(describeProcedureEvent({name: "upgrade", phase: "succeeded"})).toBe("upgrade procedure completed");

    expect(describeProcedureEvent({name: "install", phase: "failed", code: "install_failed"}))
        .toBe("install procedure failed because it reported an error");
});
