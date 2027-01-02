import {readFileSync} from "node:fs";

import {describe, expect, it} from "vitest";

import {
    MAX_FRAME_HEIGHT,
    MAX_MESSAGE_BYTES,
    MAX_TOAST_LENGTH,
    MIN_FRAME_HEIGHT,
    PROTOCOL_VERSION,
    THEME_TOKEN_NAMES,
    clampFrameHeight,
    createMessageId,
    messageBytes,
    normaliseDashboardPath,
    parseFrameMessage,
    parseHostMessage,
} from "../../../sdk/dashboard/src/protocol";

const ID = "3c1e7a8e-5b2f-4f3a-9c1d-2b4a6c8e0f12";

function label(data: unknown): string {
    try {
        return JSON.stringify(data)?.slice(0, 120) ?? String(data);
    } catch {
        return "hostile value";
    }
}

function envelope(type: string, extra: Record<string, unknown> = {}): Record<string, unknown> {
    return {v: PROTOCOL_VERSION, id: ID, type, ...extra};
}

function contextMessage(extra: Record<string, unknown> = {}): Record<string, unknown> {
    return envelope("context", {
        workspaceId: "ws-1",
        scope: {kind: "workspace", id: "scope-1", name: "Example workspace"},
        activationId: "act-1",
        packageId: "acme/server-status",
        version: "1.2.0",
        permissions: ["instance.read"],
        locale: "en-AU",
        ...extra,
    });
}

function requestMessage(extra: Record<string, unknown> = {}): Record<string, unknown> {
    return envelope("request", {
        requestId: ID,
        operationId: "instance.list",
        parameters: {limit: 10},
        ...extra,
    });
}

describe("the extension bridge protocol", () => {
    it("derives the documented token list from the dashboard style sheet", () => {
        const styles: string = readFileSync("src/styles/index.css", "utf8");
        const declared: string[] = [...styles.matchAll(/^\s*--([a-z0-9-]+):/gm)].map(match => match[1]!);
        const themed: Set<string> = new Set(declared);

        expect([...THEME_TOKEN_NAMES].sort()).toEqual(
            [...themed].filter(name => !name.startsWith("text-") && !name.startsWith("font-")
                && !name.startsWith("radius-") && !name.startsWith("color-") && !name.startsWith("border-color-")
                && !name.startsWith("shadow-")
                && name !== "breakpoint-sm" && name !== "breakpoint-md" && name !== "breakpoint-lg"
                && name !== "breakpoint-xl" && name !== "animate-rise" && name !== "animate-slide"
                && name !== "animate-turn" && name !== "animate-breathe").sort(),
        );

        expect(new Set(THEME_TOKEN_NAMES).size).toBe(THEME_TOKEN_NAMES.length);
    });

    it("creates unique UUID identifiers", () => {
        const first: string = createMessageId();
        const second: string = createMessageId();

        expect(first).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
        expect(second).not.toBe(first);
    });

    it("measures UTF-8 message size and clamps frame heights", () => {
        expect(messageBytes({a: "x"})).toBe(9);
        expect(messageBytes("\u00e9")).toBe(4);
        expect(clampFrameHeight(10)).toBe(MIN_FRAME_HEIGHT);
        expect(clampFrameHeight(400.4)).toBe(400);
        expect(clampFrameHeight(99_999)).toBe(MAX_FRAME_HEIGHT);
        expect(clampFrameHeight(Number.NaN)).toBe(MIN_FRAME_HEIGHT);
    });
});

describe("host messages accepted by the frame", () => {
    it("accepts a valid context, theme, response and error", () => {
        const context = parseHostMessage(contextMessage({
            instance: {id: "instance-1", name: "Survival"},
        }));

        expect(context).toMatchObject({
            type: "context",
            workspaceId: "ws-1",
            scope: {kind: "workspace", id: "scope-1", name: "Example workspace"},
            instance: {id: "instance-1", name: "Survival"},
            packageId: "acme/server-status",
            permissions: ["instance.read"],
        });

        expect(parseHostMessage(envelope("theme", {
            mode: "dark",
            tokens: {ground: "oklch(0.135 0.003 250)", "here": "oklch(from var(--azure) 0.7 0.16 h)"},
            revision: 3,
        }))).toMatchObject({type: "theme", mode: "dark", revision: 3});

        expect(parseHostMessage(envelope("theme.changed", {
            mode: "light",
            tokens: {ground: "oklch(0.985 0 0)"},
            revision: 4,
        }))).toMatchObject({type: "theme.changed", revision: 4});

        expect(parseHostMessage(envelope("response", {
            requestId: ID,
            ok: true,
            result: {items: []},
        }))).toMatchObject({type: "response", ok: true, result: {items: []}});

        expect(parseHostMessage(envelope("response", {
            requestId: ID,
            ok: false,
            error: {code: "forbidden", message: "Not allowed.", retryable: false},
        }))).toMatchObject({type: "response", ok: false, error: {code: "forbidden"}});

        expect(parseHostMessage(envelope("error", {
            code: "extension_degraded",
            message: "The plugin is degraded.",
            retryable: true,
        }))).toMatchObject({type: "error", code: "extension_degraded", retryable: true});

        expect(parseHostMessage(envelope("connect"))).toMatchObject({type: "connect"});
    });

    it("leaves out tokens it does not know and keeps the rest of the theme", () => {
        expect(parseHostMessage(envelope("theme", {
            mode: "light",
            tokens: {"ground": "white", "--ground": "red", "invented-later": 12},
            revision: 1,
        }))).toMatchObject({type: "theme", tokens: {ground: "white"}});

        expect(parseHostMessage(envelope("theme.tokens", {tokens: {field: "white", unknown: "red"}, revision: 1})))
            .toEqual(envelope("theme.tokens", {tokens: {field: "white"}, revision: 1}));
    });

    it("rejects malformed host messages and hostile values", () => {
        const cases: readonly unknown[] = [
            null,
            undefined,
            "context",
            42,
            [],
            {},
            {v: 2, id: ID, type: "connect"},
            {v: 1, id: "not-a-uuid", type: "connect"},
            envelope("context", {workspaceId: "x".repeat(201)}),
            contextMessage({scope: {kind: "galaxy", id: "s", name: "S"}}),
            contextMessage({scope: {kind: "workspace", id: "", name: "S"}}),
            contextMessage({packageId: "../evil"}),
            contextMessage({version: "latest"}),
            contextMessage({permissions: "instance.read"}),
            contextMessage({permissions: Array.from({length: 65}, () => "instance.read")}),
            contextMessage({locale: "en-AU", extra: true}),
            contextMessage({activationId: undefined}),
            envelope("theme", {mode: "contrast", tokens: {}, revision: 1}),
            envelope("theme", {mode: "light", tokens: {ground: 12}, revision: 1}),
            envelope("theme", {mode: "light", tokens: {}, revision: -1}),
            envelope("theme.tokens", {tokens: {field: 12}, revision: 1}),
            envelope("theme.tokens", {tokens: {}, revision: "1"}),
            envelope("theme", {mode: "light", tokens: {}, revision: 1, extra: true}),
            envelope("response", {requestId: ID, ok: true}),
            envelope("response", {requestId: "bad", ok: true, result: 1}),
            envelope("response", {requestId: ID, ok: false, error: {code: "x", message: ""}}),
            envelope("response", {requestId: ID, ok: "yes", result: 1}),
            envelope("error", {code: "x", message: "y", retryable: "yes"}),
            envelope("unknown"),
            new Proxy({}, {get() {
                throw new Error("hostile getter");
            }}),
        ];

        for (const data of cases) {
            expect(parseHostMessage(data), label(data)).toBeUndefined();
        }

        expect(parseHostMessage(envelope("context", {
            workspaceId: "ws-1",
            scope: {kind: "workspace", id: "scope-1", name: "Example"},
            activationId: "act-1",
            packageId: "acme/server-status",
            version: "1.2.0",
            permissions: [],
            locale: "en-AU",
            note: "x".repeat(MAX_MESSAGE_BYTES),
        }))).toBeUndefined();
    });
});

describe("frame messages accepted by the dashboard", () => {
    it("accepts start, ready, resize, navigate, toast and both request shapes", () => {
        expect(parseFrameMessage(envelope("ready", {
            challenge: ID,
            proof: "0123456789abcdef0123456789abcdef",
        }))).toMatchObject({type: "ready"});

        expect(parseFrameMessage(envelope("start", {startId: ID}))).toMatchObject({type: "start", startId: ID});
        expect(parseFrameMessage(envelope("ready"))).toBeUndefined();
        expect(parseFrameMessage(envelope("ready", {challenge: ID, proof: "short"}))).toBeUndefined();
        expect(parseFrameMessage(envelope("start", {startId: "not-a-uuid"}))).toBeUndefined();
        expect(parseFrameMessage(envelope("resize", {height: 320}))).toMatchObject({type: "resize", height: 320});

        expect(parseFrameMessage(envelope("navigate", {path: "/w/demo/instances?tab=1#top"}))).toMatchObject({
            type: "navigate",
            path: "/w/demo/instances?tab=1#top",
        });

        expect(parseFrameMessage(envelope("toast", {level: "success", message: "Saved."}))).toMatchObject({
            type: "toast",
            level: "success",
        });

        expect(parseFrameMessage(requestMessage({
            idempotencyKey: "deploy-42",
            body: {force: true},
        }))).toMatchObject({
            type: "request",
            operationId: "instance.list",
            parameters: {limit: 10},
            body: {force: true},
            idempotencyKey: "deploy-42",
        });

        expect(parseFrameMessage(envelope("request", {
            requestId: ID,
            method: "storage.get",
            params: {key: "hello"},
        }))).toMatchObject({
            type: "request",
            method: "storage.get",
            params: {key: "hello"},
        });
    });

    it("rejects malformed, oversized and hostile frame messages", () => {
        const cases: readonly unknown[] = [
            null,
            "ready",
            {},
            {v: 1, id: "123", type: "ready"},
            envelope("ready", {extra: 1}),
            envelope("resize", {height: 0}),
            envelope("resize", {height: -1}),
            envelope("resize", {height: Number.NaN}),
            envelope("resize", {height: Number.POSITIVE_INFINITY}),
            envelope("resize", {height: "300"}),
            envelope("navigate", {path: ""}),
            envelope("navigate", {path: "settings"}),
            envelope("toast", {level: "debug", message: "Hi"}),
            envelope("toast", {level: "info", message: ""}),
            envelope("toast", {level: "info", message: "x".repeat(MAX_TOAST_LENGTH + 1)}),
            envelope("toast", {level: "info", message: "Line\nBreak"}),
            envelope("request", {requestId: ID}),
            envelope("request", {requestId: ID, operationId: "instance.list", method: "storage.get"}),
            envelope("request", {requestId: ID, operationId: ""}),
            envelope("request", {requestId: ID, operationId: "instance.list", parameters: []}),
            envelope("request", {requestId: ID, operationId: "instance.list", method2: "x"}),
            envelope("request", {requestId: ID, method: "1bad"}),
            envelope("request", {requestId: ID, method: "storage.get", idempotencyKey: "bad key"}),
            envelope("request", {requestId: "nope", method: "storage.get"}),
            envelope("request", {requestId: ID, operationId: "instance.list", body: "x".repeat(MAX_MESSAGE_BYTES)}),
            envelope("toast", {level: "info", message: "ok", extra: true}),
            envelope("unknown"),
            new Proxy({}, {get() {
                throw new Error("hostile getter");
            }}),
        ];

        for (const data of cases) {
            expect(parseFrameMessage(data), label(data)).toBeUndefined();
        }
    });
});

describe("dashboard navigation normalisation", () => {
    it("keeps ordinary dashboard paths, queries and fragments", () => {
        expect(normaliseDashboardPath("/w/demo/instances")).toBe("/w/demo/instances");
        expect(normaliseDashboardPath("/w/demo/instances?tab=logs#latest")).toBe("/w/demo/instances?tab=logs#latest");
        expect(normaliseDashboardPath("/w/demo/../demo/settings")).toBe("/w/demo/settings");
        expect(normaliseDashboardPath("/settings/extensions")).toBe("/settings/extensions");
        expect(normaliseDashboardPath("/w/100%25")).toBe("/w/100%25");
    });

    it.each([
        "",
        "instances",
        "https://evil.example/",
        "//evil.example/path",
        "///evil.example",
        "/\\evil.example",
        "/w/\\evil",
        "/api",
        "/api/",
        "/api/v1/instances",
        "/API/v1/instances",
        "/extensions",
        "/extensions/abc/index.html",
        "/%61pi/v1/instances",
        "/%2561pi/v1/instances",
        "/w/../api/v1/instances",
        "/%2e%2e/api/v1/instances",
        "/%2f%2fevil.example",
        "/%5cevil.example",
        "/%255cevil.example",
        "/w/%00/demo",
        "/w/\u0007demo",
        "/w/demo\n",
        `/${"a".repeat(2_100)}`,
        "/%",
        "/%zz",
    ])("refuses %j", path => {
        expect(normaliseDashboardPath(path)).toBeUndefined();
    });
});
