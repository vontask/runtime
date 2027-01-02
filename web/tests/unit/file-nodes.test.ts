// @vitest-environment node
import {expect, it} from "vitest";

import {buildFolders, listRows, matchPath, type FolderContent} from "@/features/files/file-nodes";

const PATHS = [
    "server.properties",
    "plugins/Essentials/config.yml",
    "plugins/Essentials/worth.yml",
    "plugins/claims.jar",
    "config/paper-10.yml",
    "config/paper-9.yml",
];

const folders = buildFolders(PATHS.map(path => ({path, value: path})));

function draw(opened: readonly string[]): readonly string[] {
    return listRows(folder => folders.get(folder), new Set(opened))
        .map(({node, depth}) => `${"  ".repeat(depth)}${node.name}${node.kind === "folder" ? "/" : ""}`);
}

it("puts folders before files and sorts numbers by their value", () => {
    expect(draw(["config"])).toEqual(["config/", "  paper-9.yml", "  paper-10.yml", "plugins/", "server.properties"]);
});

it("draws a nested folder only while every folder above it is open", () => {
    expect(draw(["plugins/Essentials"])).toEqual(["config/", "plugins/", "server.properties"]);

    expect(draw(["plugins", "plugins/Essentials"])).toEqual([
        "config/",
        "plugins/",
        "  Essentials/",
        "    config.yml",
        "    worth.yml",
        "  claims.jar",
        "server.properties",
    ]);
});

it("says which opened folder is still loading and which cannot be read", () => {
    const contents: Readonly<Record<string, FolderContent<string>>> = {
        "": [
            {path: "logs", name: "logs", kind: "folder", value: undefined},
            {path: "world", name: "world", kind: "folder", value: undefined},
        ],
        logs: new Error("gone"),
    };

    const rows = listRows(folder => contents[folder], new Set(["logs", "world"]));

    expect(rows.map(({state}) => state)).toEqual(["failed", "pending"]);
});

it("matches words in any part of a path", () => {
    expect(matchPath("plugins/Essentials/config.yml", "ess conf")).toBe(true);
    expect(matchPath("plugins/Essentials/config.yml", "ess jar")).toBe(false);
    expect(matchPath("plugins/Essentials/config.yml", "")).toBe(true);
});

it("gives a folder that was named its own value, whether or not something lies beneath it", () => {
    const named = buildFolders([
        {path: "world/level.dat", value: "level"},
        {path: "world", value: "world", kind: "folder"},
        {path: "logs", value: "logs", kind: "folder"},
    ]);

    expect(named.get("")?.map(({name, value}) => `${name}=${value}`)).toEqual(["logs=logs", "world=world"]);
    expect(named.get("world")).toHaveLength(1);
    expect(named.get("logs")).toEqual([]);
});
