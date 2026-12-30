import {QueryClient} from "@tanstack/react-query";
import {afterEach, beforeEach, describe, expect, it, vi} from "vitest";

import {createParser, followEvents, resolveResources, type FeedMessage} from "@/api/feed";

function parseAll(...chunks: readonly string[]): readonly FeedMessage[] {
    const messages: FeedMessage[] = [];

    chunks.forEach(createParser(message => messages.push(message)));

    return messages;
}

describe("createParser", () => {
    it("reads messages split anywhere, including inside a CRLF pair", () => {
        const text = "id: 7\r\nevent: scope.created\r\ndata: {\"a\":1}\r\ndata: 2\r\n\r\n: heartbeat\r\n\r\n";
        const expected = [{id: "7", type: "scope.created", data: "{\"a\":1}\n2"}];

        expect(parseAll(text)).toEqual(expected);
        expect(parseAll(...text)).toEqual(expected);
    });

    it("holds an unfinished message back", () => {
        expect(parseAll("event: a\ndata: 1\n")).toEqual([]);
    });
});

it("names dependants and admits when an event is unknown", () => {
    expect(resolveResources("operation.updated")).toEqual(["operation", "instance", "deployment"]);
    expect(resolveResources("asset.created")).toBeUndefined();
});

describe("followEvents", () => {
    const encoder = new TextEncoder();
    const states: string[] = [];

    let streams: ReadableStreamDefaultController<Uint8Array>[];
    let stop: () => void;
    let fetcher: ReturnType<typeof vi.fn<(url: string, init: RequestInit) => Promise<Response>>>;
    let refresh: ReturnType<typeof vi.fn>;

    const onDenied = vi.fn();

    function send(index: number, text: string): Promise<unknown> {
        streams[index]!.enqueue(encoder.encode(text));

        return vi.advanceTimersByTimeAsync(300);
    }

    beforeEach(() => {
        vi.useFakeTimers();
        streams = [];
        states.length = 0;
        onDenied.mockReset();

        fetcher = vi.fn(() => Promise.resolve(new Response(new ReadableStream<Uint8Array>({
            start: controller => {
                streams.push(controller);
            },
        }))));

        vi.stubGlobal("fetch", fetcher);

        const client = new QueryClient();

        refresh = vi.fn(() => Promise.resolve());
        client.invalidateQueries = refresh as typeof client.invalidateQueries;
        stop = followEvents({workspaceId: "w", client, onState: state => states.push(state), onDenied});
    });

    afterEach(() => {
        stop();
        vi.useRealTimers();
        vi.unstubAllGlobals();
    });

    function refreshedKeys(): readonly unknown[] {
        return refresh.mock.calls.map(([filter]) => (filter as {queryKey: unknown}).queryKey);
    }

    it("coalesces a burst into one refresh for each resource", async () => {
        await vi.advanceTimersByTimeAsync(0);
        await send(0, "id: 1\nevent: secret.created\ndata: {}\n\nid: 2\nevent: secret.updated\ndata: {}\n\n");

        expect(states).toEqual(["live"]);
        expect(refreshedKeys()).toEqual([["w", "secret"], ["w", "audit"]]);
    });

    it("resumes from the last event and does not reload when the server replays", async () => {
        await vi.advanceTimersByTimeAsync(0);
        await send(0, "id: 41\nevent: secret.created\ndata: {}\n\n");
        refresh.mockClear();
        streams[0]!.close();
        await vi.advanceTimersByTimeAsync(5000);

        expect(new Headers(fetcher.mock.calls[1]![1].headers).get("Last-Event-ID")).toBe("41");
        await send(1, "id: 42\nevent: secret.updated\ndata: {}\n\n");
        expect(refreshedKeys()).not.toContainEqual(["w"]);
    });

    it("reloads everything when the server could not resume", async () => {
        await vi.advanceTimersByTimeAsync(0);
        await send(0, "id: 41\nevent: secret.created\ndata: {}\n\n");
        refresh.mockClear();
        await send(0, "id: 90\nevent: stream.reset\ndata: {}\n\n");

        expect(refreshedKeys()).toEqual([["w"]]);
    });

    it("reloads everything for an event it does not know", async () => {
        await vi.advanceTimersByTimeAsync(0);
        await send(0, "id: 5\nevent: asset.created\ndata: {}\n\n");

        expect(refreshedKeys()).toEqual([["w"]]);
    });

    it("reports a lost connection, recovers, and stops when asked", async () => {
        await vi.advanceTimersByTimeAsync(0);
        streams[0]!.error(new Error("reset"));
        await vi.advanceTimersByTimeAsync(5000);
        expect(states).toEqual(["live", "lost", "live"]);

        stop();
        streams[1]!.error(new Error("reset"));
        await vi.advanceTimersByTimeAsync(60_000);
        expect(fetcher).toHaveBeenCalledTimes(2);
    });

    it("hands over when the session has ended", async () => {
        await vi.advanceTimersByTimeAsync(0);
        fetcher.mockResolvedValue(new Response(null, {status: 401}));
        streams[0]!.close();
        await vi.advanceTimersByTimeAsync(3000);

        expect(onDenied).toHaveBeenCalled();
    });
});
