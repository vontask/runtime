// @vitest-environment node
import {describe, expect, it} from "vitest";

import {formatPath, formatValue, parsePath, parseValue, type Segment} from "@/features/configuration/patch-path";

describe("patch paths", () => {
    it.each<[string, Segment[]]>([
        ["server.max-players", ["server", "max-players"]],
        ["\"max.players\".limit", ["max.players", "limit"]],
        ["servers[name=lobby].players", ["servers", {match: {name: "lobby"}}, "players"]],
        ["rules[port=25565,active=true]", ["rules", {match: {port: 25565, active: true}}]],
        ["rules[port=\"25565\"]", ["rules", {match: {port: "25565"}}]],
        ["[name=\"a,b]\"].x", [{match: {name: "a,b]"}}, "x"]],
    ])("round trips %s", (text, path) => {
        expect(parsePath(text)).toEqual(path);
        expect(formatPath(path)).toBe(text);
    });

    it.each(["", "a..b", ".a", "a.", "a[", "a[name]", "a[name=x", "\"open", "a[x=1]b", "a[]"])(
        "refuses %j",
        text => expect(() => parsePath(text)).toThrow(),
    );
});

describe("values", () => {
    it("keeps the type through editing", () => {
        for (const value of ["lobby", "25", "true", "null", "", 25, true, null, ["a"], {a: 1}, "\"quoted\""]) {
            expect(parseValue(formatValue(value))).toEqual(value);
        }
    });
});
