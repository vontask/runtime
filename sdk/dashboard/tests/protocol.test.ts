import assert from "node:assert/strict";
import {test} from "node:test";

import {connect, type ThemeState} from "../src/index.ts";
import {
    FIRST_TOKEN_NAMES,
    LATER_TOKEN_NAMES,
    PROTOCOL_VERSION,
    THEME_TOKEN_NAMES,
    clampFrameHeight,
    createMessageId,
    normaliseDashboardPath,
    parseFrameMessage,
    parseHostMessage,
} from "../src/protocol.ts";

import {parseHostMessage as parseEarlier} from "./fixtures/earlier-sdk.js";

const id = createMessageId();

void test("accepts valid host messages and rejects hostile ones", () => {
    const context = parseHostMessage({
        v: PROTOCOL_VERSION,
        id,
        type: "context",
        workspaceId: "workspace-1",
        scope: {kind: "group", id: "group-1", name: "Production"},
        activationId: "activation-1",
        packageId: "acme/server-status",
        version: "1.0.0",
        permissions: ["instance.read"],
        locale: "en-AU",
    });

    assert.equal(context?.type, "context");

    const theme = parseHostMessage({
        v: PROTOCOL_VERSION,
        id,
        type: "theme.changed",
        mode: "dark",
        tokens: {ground: "oklch(0.135 0.003 250)"},
        revision: 2,
    });

    assert.equal(theme?.type, "theme.changed");

    const hostile: readonly unknown[] = [
        undefined,
        null,
        "connect",
        [],
        {v: 2, id, type: "connect"},
        {v: PROTOCOL_VERSION, id: "nope", type: "connect"},
        {v: PROTOCOL_VERSION, id, type: "theme", mode: "dark", tokens: {ground: 12}, revision: 1},
        {v: PROTOCOL_VERSION, id, type: "theme", mode: "dark", tokens: {}, revision: 1, extra: true},
        {v: PROTOCOL_VERSION, id, type: "error", code: "x", message: "y", retryable: "yes"},
        new Proxy({}, {get() {
            throw new Error("hostile getter");
        }}),
    ];

    for (const message of hostile) {
        assert.equal(parseHostMessage(message), undefined);
    }
});

void test("keeps a theme whose tokens it does not all know", () => {
    const theme = parseHostMessage({
        v: PROTOCOL_VERSION,
        id,
        type: "theme",
        mode: "dark",
        tokens: {ground: "black", invented: "red"},
        revision: 1,
    });

    assert.equal(theme?.type, "theme");

    if (theme?.type === "theme") {
        assert.deepEqual(theme.tokens, {ground: "black"});
    }
});

void test("keeps the first tokens as the earlier SDK knows them", () => {
    const fill = (names: readonly string[]): unknown => ({
        v: PROTOCOL_VERSION,
        id,
        type: "theme",
        mode: "dark",
        tokens: Object.fromEntries(names.map(name => [name, "black"])),
        revision: 1,
    });

    assert.equal(parseEarlier(fill(FIRST_TOKEN_NAMES))?.type, "theme");

    // This is why every later token has to travel apart.
    for (const name of LATER_TOKEN_NAMES) {
        assert.equal(parseEarlier(fill([name])), undefined);
    }

    assert.equal(parseEarlier({v: PROTOCOL_VERSION, id, type: "theme.tokens", tokens: {}, revision: 1}), undefined);
});

void test("joins the later tokens with the theme of the same revision", async () => {
    const frame = new EventTarget();

    Object.defineProperty(frame, "parent", {value: frame});
    Object.defineProperty(globalThis, "window", {value: frame, configurable: true});

    const {port1, port2} = new MessageChannel();
    const connecting = connect({autoResize: false});
    const handover = new Event("message");

    Object.defineProperty(handover, "data", {value: {v: PROTOCOL_VERSION, id, type: "connect"}});
    Object.defineProperty(handover, "source", {value: frame});
    Object.defineProperty(handover, "ports", {value: [port2]});
    frame.dispatchEvent(handover);

    const send = (type: string, extra: object): void => port1.postMessage({v: PROTOCOL_VERSION, id, type, ...extra});

    send("context", {
        workspaceId: "workspace-1",
        scope: {kind: "group", id: "group-1", name: "Production"},
        activationId: "activation-1",
        packageId: "acme/server-status",
        version: "1.0.0",
        permissions: [],
        locale: "en-AU",
    });

    send("theme.tokens", {tokens: {field: "white"}, revision: 1});
    send("theme", {mode: "light", tokens: {ground: "white"}, revision: 1});

    const client = await connecting;

    try {
        assert.deepEqual(client.theme.tokens, {ground: "white", field: "white"});

        const changed = new Promise<ThemeState>(resolve => {
            client.onTheme(resolve);
        });

        // Tokens of another revision belong to another theme.
        send("theme.changed", {mode: "dark", tokens: {ground: "black"}, revision: 2});

        assert.deepEqual((await changed).tokens, {ground: "black"});
    } finally {
        client.close();
        port1.close();
        Reflect.deleteProperty(globalThis, "window");
    }
});

void test("accepts valid frame messages and rejects unsafe navigation and oversized payloads", () => {
    assert.equal(parseFrameMessage({
        v: PROTOCOL_VERSION,
        id,
        type: "ready",
        challenge: id,
        proof: "0123456789abcdef0123456789abcdef",
    })?.type, "ready");

    assert.equal(parseFrameMessage({v: PROTOCOL_VERSION, id, type: "ready"}), undefined);
    assert.equal(parseFrameMessage({v: PROTOCOL_VERSION, id, type: "start", startId: id})?.type, "start");
    assert.equal(parseFrameMessage({v: PROTOCOL_VERSION, id, type: "resize", height: 320})?.type, "resize");

    const backend = parseFrameMessage({
        v: PROTOCOL_VERSION,
        id,
        type: "request",
        requestId: createMessageId(),
        method: "POST /notes",
        params: {body: "note", method: "manual", query: "keep"},
        idempotencyKey: "key-1",
    });

    assert.equal(backend?.type, "request");

    if (backend?.type === "request" && "method" in backend) {
        assert.deepEqual(backend.params, {body: "note", method: "manual", query: "keep"});
    }

    const hostile: readonly unknown[] = [
        {v: PROTOCOL_VERSION, id, type: "navigate", path: "//evil.example"},
        {v: PROTOCOL_VERSION, id, type: "navigate", path: "/api/v1/instances"},
        {v: PROTOCOL_VERSION, id, type: "navigate", path: "/extensions/abc/index.html"},
        {v: PROTOCOL_VERSION, id, type: "navigate", path: "/%2f%2fevil.example"},
        {v: PROTOCOL_VERSION, id, type: "navigate", path: "/%5cevil.example"},
        {v: PROTOCOL_VERSION, id, type: "toast", level: "info", message: "x".repeat(501)},
        {v: PROTOCOL_VERSION, id, type: "request", requestId: createMessageId(), operationId: "instance.list",
            body: "x".repeat(70_000)},
    ];

    for (const message of hostile) {
        assert.equal(parseFrameMessage(message), undefined);
    }

    assert.equal(normaliseDashboardPath("/w/demo/instances?tab=1"), "/w/demo/instances?tab=1");
    assert.equal(normaliseDashboardPath("/w/../api/v1"), undefined);
    assert.equal(clampFrameHeight(5), 120);
    assert.equal(clampFrameHeight(5_000), 4_000);
    assert.ok(THEME_TOKEN_NAMES.includes("ground"));
});
