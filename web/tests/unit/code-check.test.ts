// @vitest-environment node
import {expect, it} from "vitest";

import {findMistakes} from "@/ui/code-check";

it("accepts a template that is valid once its variables have values", () => {
    expect(findMistakes("server.json", "{\"port\": ${server.port}, \"name\": \"${name}\"}")).toEqual([]);
    expect(findMistakes("server.yaml", "ports: [${server.port}]\nname: ${name}\n")).toEqual([]);
});

it("marks the place where a structured file cannot be read", () => {
    const [json] = findMistakes("server.json", "{\"port\": 1,, \"name\": 2}");
    const [yaml] = findMistakes("server.yaml", "limits: {players: 5\nname: a\n");

    expect(json?.from).toBe(11);
    expect(yaml?.severity).toBe("error");
});

it("says nothing about formats without a strict syntax", () => {
    expect(findMistakes("notes.txt", "{,")).toEqual([]);
});
