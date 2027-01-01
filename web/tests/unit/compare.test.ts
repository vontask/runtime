// @vitest-environment node
import {expect, it} from "vitest";

import {compareContents, type Contents} from "@/features/releases/compare";

function contents(details: Partial<Contents>): Contents {
    return {digest: "x", files: [], variables: new Map(), workload: {}, ...details};
}

it("finds file changes, including a changed mode with the same bytes", () => {
    const result = compareContents(
        contents({files: [
            {path: "same", digest: "1", size: 1},
            {path: "mode", digest: "2", size: 1},
            {path: "gone", digest: "3", size: 1},
        ]}),
        contents({digest: "y", files: [
            {path: "same", digest: "1", size: 1, template: false},
            {path: "mode", digest: "2", size: 1, executable: true},
            {path: "new", digest: "4", size: 1},
        ]}),
    );

    expect(result).toMatchObject({identical: false, added: ["new"], changed: ["mode"], removed: ["gone"]});
});

it("ignores key order in the workload but not list order", () => {
    const before = contents({workload: {image: "a", resources: {cpu: 1, memory: 2}, command: ["x", "y"]}});

    expect(compareContents(before, contents({
        workload: {command: ["x", "y"], resources: {memory: 2, cpu: 1}, image: "a"},
    })).workload).toBe(false);

    expect(compareContents(before, contents({
        workload: {image: "a", resources: {cpu: 1, memory: 2}, command: ["y", "x"]},
    })).workload).toBe(true);
});

it("does not claim a change for an unpinned secret", () => {
    const pinned = contents({variables: new Map([["KEY", {secret: {id: "s", version: 2}}], ["OLD", {literal: "1"}]])});

    expect(compareContents(pinned, contents({variables: new Map([["KEY", {secret: {id: "s"}}]])})).variables)
        .toEqual(["OLD"]);

    expect(compareContents(pinned, contents({variables: new Map([
        ["KEY", {secret: {id: "s", version: 3}}],
        ["OLD", {literal: "1"}],
    ])})).variables).toEqual(["KEY"]);
});
