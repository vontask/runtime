// @vitest-environment node
import {Query, QueryClient, QueryObserver} from "@tanstack/react-query";
import {afterEach, beforeEach, describe, expect, it, vi, type MockInstance} from "vitest";

import {createParser, followEvents, resolveResources, type FeedMessage} from "@/api/feed";
import {refreshResources} from "@/api/refresh";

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
    expect(resolveResources("operation.updated")).toEqual(["operation", "instance", "deployment", "retained"]);
    expect(resolveResources("asset.created")).toBeUndefined();
});

describe("followEvents", () => {
    const encoder = new TextEncoder();
    const states: string[] = [];

    let streams: ReadableStreamDefaultController<Uint8Array>[];
    let stop: () => void;
    let fetcher: ReturnType<typeof vi.fn<(url: string, init: RequestInit) => Promise<Response>>>;
    let refresh: MockInstance<Query["invalidate"]>;

    const onDenied = vi.fn();
    const EVERYTHING = [["w", "secret", "list"], ["w", "audit", "list"], ["w", "scope"]];
    const CACHED = [...EVERYTHING, ["w", "history", "release"], ["other", "secret", "list"]];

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

        CACHED.forEach(key => client.setQueryData(key, {}));

        refresh = vi.spyOn(Query.prototype, "invalidate");
        stop = followEvents({workspaceId: "w", client, onState: state => states.push(state), onDenied});
    });

    afterEach(() => {
        stop();
        vi.useRealTimers();
        vi.unstubAllGlobals();
        refresh.mockRestore();
    });

    function refreshedKeys(): readonly unknown[] {
        return (refresh.mock.contexts as Query[]).map(query => query.queryKey);
    }

    it("coalesces a burst into one refresh for each resource", async () => {
        await vi.advanceTimersByTimeAsync(0);
        await send(0, "id: 1\nevent: secret.created\ndata: {}\n\nid: 2\nevent: secret.updated\ndata: {}\n\n");

        expect(states).toEqual(["live"]);
        expect(refreshedKeys()).toEqual([["w", "secret", "list"], ["w", "audit", "list"]]);
    });

    it("resumes from the last event and does not reload when the server replays", async () => {
        await vi.advanceTimersByTimeAsync(0);
        await send(0, "id: 41\nevent: secret.created\ndata: {}\n\n");
        refresh.mockClear();
        streams[0]!.close();
        await vi.advanceTimersByTimeAsync(5000);

        expect(new Headers(fetcher.mock.calls[1]![1].headers).get("Last-Event-ID")).toBe("41");
        await send(1, "id: 42\nevent: secret.updated\ndata: {}\n\n");
        expect(refreshedKeys()).toEqual([["w", "secret", "list"], ["w", "audit", "list"]]);
    });

    it("reloads everything when the server could not resume", async () => {
        await vi.advanceTimersByTimeAsync(0);
        await send(0, "id: 41\nevent: secret.created\ndata: {}\n\n");
        refresh.mockClear();
        await send(0, "id: 90\nevent: stream.reset\ndata: {}\n\n");

        expect(refreshedKeys()).toEqual(EVERYTHING);
    });

    it("reloads everything for an event it does not know", async () => {
        await vi.advanceTimersByTimeAsync(0);
        await send(0, "id: 5\nevent: asset.created\ndata: {}\n\n");

        expect(refreshedKeys()).toEqual(EVERYTHING);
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

it("asks for the impact of a draft only after the page knows whether it is still open", async () => {
    const client = new QueryClient();
    const preview = vi.fn(() => Promise.resolve("impact"));
    const observer = new QueryObserver(client, {queryKey: ["w", "draft", "preview", "d"], queryFn: preview});
    const leave = observer.subscribe(() => undefined);

    const standing = new QueryObserver(client, {
        queryKey: ["w", "proposal", "one", "p"],
        queryFn: () => Promise.resolve(preview.mock.calls.length === 0 ? "open" : "published"),
    });

    // Stands for a page that stops showing the impact once the proposal has closed.
    const close = standing.subscribe(({data}) => data === "published" && leave());

    await vi.waitFor(() => expect(preview).toHaveBeenCalledTimes(1));

    await refreshResources(client, "w", () => true);

    expect(standing.getCurrentResult().data).toBe("published");
    expect(preview).toHaveBeenCalledTimes(1);

    close();
});
