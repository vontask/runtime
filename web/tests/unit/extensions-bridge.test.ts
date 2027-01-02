import {afterEach, describe, expect, it, vi} from "vitest";

import {FrameBridge} from "@/features/extensions/frame/frame-bridge";
import {
    FIRST_TOKEN_NAMES,
    frameProof,
    LATER_TOKEN_NAMES,
    parseHostMessage,
    PROTOCOL_VERSION,
} from "../../../sdk/dashboard/src/protocol";
import type {ExtensionContext} from "../../../sdk/dashboard/src/protocol";
import {connect as connectEarlier} from "../../../sdk/dashboard/tests/fixtures/earlier-sdk.js";

const context: ExtensionContext = {
    workspaceId: "workspace-1",
    scope: {kind: "instance", id: "instance-1", name: "Survival"},
    instance: {id: "instance-1", name: "Survival"},
    activationId: "activation-1",
    packageId: "acme/server-status",
    version: "1.0.0",
    permissions: ["instance.read"],
    locale: "en-AU",
};

interface FakeIframe {
    readonly element: HTMLIFrameElement;
    readonly posted: {readonly message: unknown; readonly transfer: readonly MessagePort[]}[];
    fireLoad(): void;
    readonly contentWindow: Window;
}

function makeIframe(): FakeIframe {
    const posted: {readonly message: unknown; readonly transfer: readonly MessagePort[]}[] = [];
    const listeners = new Set<() => void>();

    const contentWindow = {
        postMessage(message: unknown, _target: string, transfer?: readonly MessagePort[]): void {
            posted.push({message, transfer: transfer ?? []});
        },
    } as unknown as Window;

    const element = {
        src: "",
        contentWindow,
        addEventListener(type: string, listener: () => void): void {
            if (type === "load") {
                listeners.add(listener);
            }
        },
        removeEventListener(type: string, listener: () => void): void {
            if (type === "load") {
                listeners.delete(listener);
            }
        },
    } as unknown as HTMLIFrameElement;

    return {
        element,
        posted,
        contentWindow,
        fireLoad(): void {
            for (const listener of [...listeners]) {
                listener();
            }
        },
    };
}

function dispatchWindowMessage(data: unknown, source: Window): void {
    const event: Event = new Event("message");

    Object.defineProperty(event, "data", {value: data});
    Object.defineProperty(event, "source", {value: source});
    window.dispatchEvent(event);
}

function message(type: string, extra: Record<string, unknown> = {}): Record<string, unknown> {
    return {v: PROTOCOL_VERSION, id: crypto.randomUUID(), type, ...extra};
}

function challengeFor(frame: FakeIframe): string {
    const posted = frame.posted.find(entry => (entry.message as {readonly type?: unknown}).type === "challenge");

    if (posted === undefined) {
        throw new Error("The frame was not challenged.");
    }

    return (posted.message as {readonly challenge: string}).challenge;
}

function connect(frame: FakeIframe, startId: string = crypto.randomUUID()): void {
    dispatchWindowMessage(message("start", {startId}), frame.contentWindow);
    frame.fireLoad();

    const challenge: string = challengeFor(frame);

    dispatchWindowMessage(
        message("ready", {challenge, proof: frameProof(startId, challenge)}),
        frame.contentWindow,
    );
}

function connectedPorts(frame: FakeIframe): readonly MessagePort[] {
    return frame.posted
        .filter(entry => (entry.message as {readonly type?: unknown}).type === "connect")
        .flatMap(entry => entry.transfer);
}

afterEach(() => {
    vi.unstubAllGlobals();
    document.documentElement.removeAttribute("data-theme");
    document.documentElement.removeAttribute("style");
});

describe("the frame bridge handshake", () => {
    it("accepts only a proven handshake from that frame's contentWindow and hands over one port once", async () => {
        const frame: FakeIframe = makeIframe();
        const onReady = vi.fn();
        const onResize = vi.fn();
        const onFailure = vi.fn();

        const bridge: FrameBridge = new FrameBridge(frame.element, {
            context,
            request: () => Promise.resolve({ok: true, result: {}}),
            onReady,
            onResize,
            onNavigate: vi.fn(),
            onToast: vi.fn(),
            onFailure,
        });

        bridge.start("https://runtime.example/extensions/abc/index.html");

        const stranger = makeIframe().contentWindow;
        const startId: string = crypto.randomUUID();

        dispatchWindowMessage(message("start", {startId}), stranger);
        dispatchWindowMessage(message("ready", {challenge: "x", proof: frameProof(startId, "x")}), stranger);
        expect(frame.posted).toHaveLength(0);
        expect(onReady).not.toHaveBeenCalled();

        dispatchWindowMessage(message("start", {startId}), frame.contentWindow);
        frame.fireLoad();

        const challenge: string = challengeFor(frame);

        // A forged proof and a ready before the challenge arrives are ignored.
        dispatchWindowMessage(message("ready", {challenge, proof: frameProof(startId, "wrong")}), frame.contentWindow);
        expect(connectedPorts(frame)).toHaveLength(0);
        expect(onReady).not.toHaveBeenCalled();

        dispatchWindowMessage(
            message("ready", {challenge, proof: frameProof(startId, challenge)}),
            frame.contentWindow,
        );

        dispatchWindowMessage(
            message("ready", {challenge, proof: frameProof(startId, challenge)}),
            frame.contentWindow,
        );

        expect(connectedPorts(frame)).toHaveLength(1);
        expect(onReady).toHaveBeenCalledTimes(1);
        expect(frame.posted.some(entry => (entry.message as {readonly type?: unknown}).type === "connect")).toBe(true);
        expect(onFailure).not.toHaveBeenCalled();

        // Window messages after the handshake are ignored, even from the same contentWindow.
        dispatchWindowMessage({...message("resize"), height: 400}, frame.contentWindow);
        expect(onResize).not.toHaveBeenCalled();

        const childPort: MessagePort = connectedPorts(frame)[0]!;

        childPort.onmessage = event => {
            const incoming = event.data as {
                type?: string;
                height?: number;
                path?: string;
                level?: string;
                message?: string;
            };

            if (incoming.type === "resize") {
                onResize(incoming.height);
            }
        };

        await vi.waitFor(() => expect(connectedPorts(frame)).toHaveLength(1));
        bridge.close();
    });

    it("refuses a frame that navigates before its first load, between load and handshake or after handshake", () => {
        for (const moment of ["before_load", "before_handshake", "after_handshake"] as const) {
            const frame: FakeIframe = makeIframe();
            const onReady = vi.fn();
            const onFailure = vi.fn();

            const bridge: FrameBridge = new FrameBridge(frame.element, {
                context,
                request: () => Promise.resolve({ok: true, result: {}}),
                onReady,
                onResize: vi.fn(),
                onNavigate: vi.fn(),
                onToast: vi.fn(),
                onFailure,
            });

            bridge.start("https://runtime.example/extensions/abc/index.html");

            if (moment === "before_load") {
                dispatchWindowMessage(message("start", {startId: crypto.randomUUID()}), frame.contentWindow);
                dispatchWindowMessage(message("start", {startId: crypto.randomUUID()}), frame.contentWindow);
            } else if (moment === "before_handshake") {
                dispatchWindowMessage(message("start", {startId: crypto.randomUUID()}), frame.contentWindow);
                frame.fireLoad();
                dispatchWindowMessage(message("start", {startId: crypto.randomUUID()}), frame.contentWindow);
            } else {
                connect(frame);
                dispatchWindowMessage(message("start", {startId: crypto.randomUUID()}), frame.contentWindow);
            }

            expect(onReady).toHaveBeenCalledTimes(moment === "after_handshake" ? 1 : 0);
            expect(onFailure).toHaveBeenCalledWith(expect.objectContaining({code: "frame_navigated"}));
            expect(connectedPorts(frame).length).toBe(moment === "after_handshake" ? 1 : 0);
        }
    });

    it("delivers context and theme over the port, then themed changes and prefixed toasts", async () => {
        const frame: FakeIframe = makeIframe();
        const onToast = vi.fn();
        const onNavigate = vi.fn();
        const onResize = vi.fn();

        const bridge: FrameBridge = new FrameBridge(frame.element, {
            context,
            request: () => Promise.resolve({ok: true, result: {}}),
            onReady: vi.fn(),
            onResize,
            onNavigate,
            onToast,
            onFailure: vi.fn(),
        });

        bridge.start("https://runtime.example/extensions/abc/index.html");
        connect(frame);

        const childPort: MessagePort = connectedPorts(frame)[0]!;
        const received: Record<string, unknown>[] = [];

        childPort.onmessage = event => {
            received.push(event.data as Record<string, unknown>);
        };

        childPort.start();

        await vi.waitFor(() => expect(received.length).toBeGreaterThanOrEqual(2));

        expect(received[0]).toMatchObject({
            type: "context",
            workspaceId: "workspace-1",
            packageId: "acme/server-status",
            scope: {kind: "instance", id: "instance-1", name: "Survival"},
        });

        expect(received[1]?.["type"]).toBe("theme");

        childPort.postMessage({...message("resize"), height: 999_999});
        childPort.postMessage({...message("navigate"), path: "/w/demo/instances"});
        childPort.postMessage({...message("toast"), level: "warning", message: "Check this."});
        childPort.postMessage({...message("navigate"), path: "//evil.example"});

        await vi.waitFor(() => expect(onToast).toHaveBeenCalled());
        expect(onResize).toHaveBeenCalledWith(4_000);
        expect(onNavigate).toHaveBeenCalledWith("/w/demo/instances");
        expect(onToast).toHaveBeenCalledWith("warning", "Plugin acme/server-status: Check this.");
        expect(onNavigate).toHaveBeenCalledTimes(1);

        bridge.close();
    });

    it("gives a plugin with an earlier SDK its theme, and sends the later tokens apart", async () => {
        vi.stubGlobal("getComputedStyle", () => ({getPropertyValue: (name: string) => `value of ${name}`}));

        const frame: FakeIframe = makeIframe();
        const onFailure = vi.fn();

        const bridge: FrameBridge = new FrameBridge(frame.element, {
            context,
            request: () => Promise.resolve({ok: true, result: {}}),
            onReady: vi.fn(),
            onResize: vi.fn(),
            onNavigate: vi.fn(),
            onToast: vi.fn(),
            onFailure,
        });

        bridge.start("https://runtime.example/extensions/abc/index.html");

        const connecting = connectEarlier({autoResize: false});

        connect(frame);

        const port: MessagePort = connectedPorts(frame)[0]!;
        const received: unknown[] = [];

        port.addEventListener("message", event => received.push(event.data));

        const handover: Event = new Event("message");

        Object.defineProperty(handover, "data", {value: message("connect")});
        Object.defineProperty(handover, "source", {value: window.parent});
        Object.defineProperty(handover, "ports", {value: [port]});
        window.dispatchEvent(handover);

        const client = await connecting;

        expect(Object.keys(client.theme.tokens).toSorted()).toEqual([...FIRST_TOKEN_NAMES].toSorted());
        expect(client.theme.tokens["ground"]).toBe("value of --ground");

        const changed = vi.fn();

        client.onTheme(changed);
        document.documentElement.dataset["theme"] = "dark";

        await vi.waitFor(() => expect(changed).toHaveBeenCalled());
        expect(client.theme.mode).toBe("dark");

        const types = received.map(data => parseHostMessage(data)?.type);
        const later = received.map(data => parseHostMessage(data)).find(item => item?.type === "theme.tokens");

        expect(types).toEqual(["context", "theme.tokens", "theme", "theme.tokens", "theme.changed"]);
        expect(later).toMatchObject({revision: 1});
        expect(Object.keys((later as {readonly tokens: object}).tokens)).toEqual([...LATER_TOKEN_NAMES]);
        expect(onFailure).not.toHaveBeenCalled();

        client.close();
        bridge.close();
    });

    it("answers requests and aborts pending work when the frame closes", async () => {
        const frame: FakeIframe = makeIframe();

        let resolveRequest: ((reply: {readonly ok: true; readonly result: unknown}) => void) | undefined;
        let signal: AbortSignal | undefined;

        const request = vi.fn((_incoming: unknown, incomingSignal: AbortSignal) => {
            signal = incomingSignal;

            return new Promise<{readonly ok: true; readonly result: unknown}>(resolve => {
                resolveRequest = resolve;
            });
        });

        const bridge: FrameBridge = new FrameBridge(frame.element, {
            context,
            request,
            onReady: vi.fn(),
            onResize: vi.fn(),
            onNavigate: vi.fn(),
            onToast: vi.fn(),
            onFailure: vi.fn(),
        });

        bridge.start("https://runtime.example/extensions/abc/index.html");
        connect(frame);

        const childPort: MessagePort = connectedPorts(frame)[0]!;
        const received: Record<string, unknown>[] = [];

        childPort.onmessage = event => {
            received.push(event.data as Record<string, unknown>);
        };

        childPort.start();

        await vi.waitFor(() => expect(received.length).toBeGreaterThanOrEqual(2));

        const requestId: string = crypto.randomUUID();

        childPort.postMessage({
            ...message("request"),
            requestId,
            operationId: "instance.list",
            parameters: {limit: 2},
            idempotencyKey: "key-1",
        });

        await vi.waitFor(() => expect(request).toHaveBeenCalled());

        expect(request.mock.calls[0]?.[0]).toMatchObject({
            workspaceId: "workspace-1",
            activationId: "activation-1",
            operationId: "instance.list",
            parameters: {limit: 2},
            idempotencyKey: "key-1",
        });

        expect(signal?.aborted).toBe(false);

        resolveRequest?.({ok: true, result: {items: []}});
        await vi.waitFor(() => expect(received.some(item => item["type"] === "response")).toBe(true));

        expect(received.find(item => item["type"] === "response")).toMatchObject({
            requestId,
            ok: true,
            result: {items: []},
        });

        childPort.postMessage({
            ...message("request"),
            requestId: crypto.randomUUID(),
            method: "storage.get",
            params: {key: "demo"},
        });

        await vi.waitFor(() => expect(request).toHaveBeenCalledTimes(2));
        expect(signal?.aborted).toBe(false);

        bridge.close();
        expect(signal?.aborted).toBe(true);
    });

    it("treats navigating the frame to another document as a lost connection", () => {
        const frame: FakeIframe = makeIframe();
        const onFailure = vi.fn();

        const bridge: FrameBridge = new FrameBridge(frame.element, {
            context,
            request: () => Promise.resolve({ok: true, result: {}}),
            onReady: vi.fn(),
            onResize: vi.fn(),
            onNavigate: vi.fn(),
            onToast: vi.fn(),
            onFailure,
        });

        bridge.start("https://runtime.example/extensions/abc/index.html");
        connect(frame);
        frame.fireLoad();

        expect(onFailure).toHaveBeenCalledWith(expect.objectContaining({code: "frame_navigated"}));
        expect(connectedPorts(frame)).toHaveLength(1);
    });

    it("reports a timeout when the frame never says ready", async () => {
        vi.useFakeTimers();

        try {
            const frame: FakeIframe = makeIframe();
            const onFailure = vi.fn();

            const bridge: FrameBridge = new FrameBridge(frame.element, {
                context,
                request: () => Promise.resolve({ok: true, result: {}}),
                onReady: vi.fn(),
                onResize: vi.fn(),
                onNavigate: vi.fn(),
                onToast: vi.fn(),
                onFailure,
            });

            bridge.start("https://runtime.example/extensions/abc/index.html");
            await vi.advanceTimersByTimeAsync(5_000);
            expect(onFailure).toHaveBeenCalledWith(expect.objectContaining({code: "ready_timeout"}));
        } finally {
            vi.useRealTimers();
        }
    });
});
