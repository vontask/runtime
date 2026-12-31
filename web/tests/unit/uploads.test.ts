// @vitest-environment node
import {createHash} from "node:crypto";

import {afterEach, beforeEach, describe, expect, it, vi} from "vitest";

import type {Schema} from "@/api/client";
import {createQueue, type UploadItem, type UploadQueue} from "@/features/sessions/file-upload";
import {createMeter, findMissing, writeDigest} from "@/features/transfers/transfer-flow";

// The client captures both when it is imported. Node's Request also refuses relative addresses.
const network = vi.hoisted(() => {
    const Native = globalThis.Request;
    const hooks = {answer: ({url}: Request): Promise<Response> => Promise.reject(new Error(`No server for ${url}.`))};

    globalThis.fetch = input => hooks.answer(input as Request);

    globalThis.Request = class extends Native {
        public constructor(input: RequestInfo | URL, options?: RequestInit) {
            super(typeof input === "string" ? new URL(input, "http://runtime.test") : input, options);
        }
    };

    return hooks;
});

const PART_SIZE = 4;

const DIGEST = /^sha-256=:(.+):$/;

function reply(status: number, body: unknown): Response {
    return new Response(JSON.stringify(body), {status, headers: {"Content-Type": "application/json"}});
}

function refusal(code: string): object {
    return {error: {code, message: code, requestId: "r"}};
}

class FakeRequest {
    public static handle: (request: FakeRequest) => void = () => undefined;

    public readonly upload: {onprogress?: (event: {loaded: number}) => void} = {};

    public readonly headers = new Map<string, string>();

    public onload: () => void = () => undefined;

    public onerror: () => void = () => undefined;

    public onabort: () => void = () => undefined;

    public onloadend: () => void = () => undefined;

    public address = new URL("http://runtime.test");

    public body = new Blob();

    public status = 0;

    public responseText = "";

    public open(_: string, address: string): void {
        this.address = new URL(address, "http://runtime.test");
    }

    public setRequestHeader(name: string, value: string): void {
        this.headers.set(name, value);
    }

    public send(body: Blob): void {
        this.body = body;

        FakeRequest.handle(this);
    }

    public abort(): void {
        this.onabort();
        this.onloadend();
    }

    public drop(): void {
        this.onerror();
        this.onloadend();
    }

    public finish(status: number, body: unknown): void {
        this.status = status;
        this.responseText = JSON.stringify(body);
        this.onload();
        this.onloadend();
    }
}

type Choice = "take" | "hold" | "drop" | "refuse";

/** A server with one agent, which keeps the parts of one upload. */
class FakeServer {
    public readonly parts = new Map<number, Uint8Array>();

    public readonly calls: string[] = [];

    /** Requests for parts that the test has not let through yet. */
    public readonly held: FakeRequest[] = [];

    public state: Schema<"TransferState"> = "running";

    public code: string | undefined;

    public begun = 0;

    private size = 0;

    public constructor(private readonly choose: (offset: number, attempt: number) => Choice = () => "take") {
        const attempts = new Map<number, number>();

        network.answer = request => this.answer(request);

        FakeRequest.handle = request => {
            const offset = Number(request.address.searchParams.get("offset"));
            const attempt: number = (attempts.get(offset) ?? 0) + 1;

            attempts.set(offset, attempt);

            switch (this.choose(offset, attempt)) {
                case "take":
                    void this.take(request);

                    break;
                case "hold":
                    this.held.push(request);

                    break;
                case "drop":
                    queueMicrotask(() => request.drop());

                    break;
                case "refuse":
                    queueMicrotask(() => request.finish(422, refusal("part_mismatch")));
            }
        };
    }

    public async take(request: FakeRequest): Promise<void> {
        const offset = Number(request.address.searchParams.get("offset"));
        const content = new Uint8Array(await request.body.arrayBuffer());
        const declared: string | undefined = DIGEST.exec(request.headers.get("Content-Digest") ?? "")?.[1];

        expect(declared).toBe(createHash("sha256").update(content).digest("base64"));

        this.parts.set(offset, content);

        if (this.received() === this.size) {
            this.state = "succeeded";
        }

        request.upload.onprogress?.({loaded: content.length});
        request.finish(200, this.describe());
    }

    public text(): string {
        const parts = [...this.parts].sort(([left], [right]) => left - right);

        return parts.map(([, content]) => new TextDecoder().decode(content)).join("");
    }

    private received(): number {
        return [...this.parts.values()].reduce((sum, {length}) => sum + length, 0);
    }

    private describe(): object {
        return {
            id: "t", purpose: "upload", state: this.state, code: this.code, size: this.size, partSize: PART_SIZE,
            received: this.received(),
        };
    }

    private async answer(request: Request): Promise<Response> {
        request.signal.throwIfAborted();

        const {pathname} = new URL(request.url);
        const name: string = pathname.split("/").at(-1) ?? "";

        this.calls.push(`${request.method} ${name}`);

        if (request.method === "DELETE") {
            this.state = "cancelled";

            return new Response(undefined, {status: 204});
        }

        switch (name) {
            case "transfers": {
                this.size = (await request.json() as {size: number}).size;

                return reply(this.begun++ === 0 ? 201 : 200, this.describe());
            }
            case "parts": {
                const received = [...this.parts].map(([offset, {length: size}]) => ({offset, size}))
                    .sort((left, right) => left.offset - right.offset);

                return reply(200, {size: this.size, partSize: PART_SIZE, received});
            }
            case "pause":
                this.state = "paused";

                break;
            case "resume":
                this.state = "running";
        }

        return reply(200, this.describe());
    }
}

const stored = vi.fn();

let queue: UploadQueue;

function only(): UploadItem {
    return queue.read()[0]!;
}

function choose(text: string, name = "world.dat"): void {
    queue.add({path: "maps"}, [new File([text], name)], new Map());
}

beforeEach(() => {
    stored.mockReset();
    vi.stubGlobal("XMLHttpRequest", FakeRequest);

    queue = createQueue("w", "i", stored);
});

afterEach(() => vi.unstubAllGlobals());

describe("an upload in parts", () => {
    it("sends every part with its digest, and finishes once the file is in place", async () => {
        const server = new FakeServer();

        choose("0123456789");

        await vi.waitFor(() => expect(only()).toMatchObject({stage: "done", done: 10}));

        expect(server.text()).toBe("0123456789");
        expect(stored).toHaveBeenCalledOnce();
    });

    it("sends lost and damaged parts again", async () => {
        const server = new FakeServer((offset, attempt) => attempt > 1 ? "take" : offset === 0 ? "drop" : "refuse");

        choose("0123456789");

        await vi.waitFor(() => expect(only().stage).toBe("done"), 10_000);

        expect(server.text()).toBe("0123456789");
    }, 12_000);

    it("pauses, and then continues with what is missing", async () => {
        const server = new FakeServer((offset, attempt) => offset > 0 && attempt === 1 ? "hold" : "take");

        choose("0123456789");

        await vi.waitFor(() => expect(server.held).toHaveLength(2));
        await vi.waitFor(() => expect(only()).toMatchObject({stage: "sending", done: 4}));

        queue.pause(only().key);

        await vi.waitFor(() => expect(only().stage).toBe("paused"));
        expect(server.state).toBe("paused");

        queue.clear();
        expect(queue.read(), "a paused upload is not finished").toHaveLength(1);

        queue.resume(only().key);

        await vi.waitFor(() => expect(only().stage).toBe("done"));
        expect(server.text()).toBe("0123456789");
        expect(server.begun).toBe(2);
    });

    it("shows a pause that somebody else asked for", async () => {
        const server = new FakeServer((_, attempt) => attempt === 1 ? "hold" : "take");

        choose("0123");

        await vi.waitFor(() => expect(server.held).toHaveLength(1));

        server.state = "paused";
        server.held[0]!.finish(409, refusal("transfer_paused"));

        await vi.waitFor(() => expect(only().stage).toBe("paused"), 3000);
    });

    it("continues when the same file is chosen after the page was closed", async () => {
        const server = new FakeServer((offset, attempt) => offset > 0 && attempt === 1 ? "hold" : "take");

        choose("0123456789");

        await vi.waitFor(() => expect(server.held).toHaveLength(2));
        await vi.waitFor(() => expect(only().done).toBe(4));

        queue.stop();

        await vi.waitFor(() => expect(only().stage).toBe("cancelled"));
        expect(server.calls, "leaving the page deletes nothing").not.toContain("DELETE t");

        const sent = vi.fn(FakeRequest.handle);

        FakeRequest.handle = sent;
        queue = createQueue("w", "i", stored);

        choose("0123456789");

        await vi.waitFor(() => expect(only().stage).toBe("done"));
        expect(server.text()).toBe("0123456789");
        expect(sent, "only the parts that were missing").toHaveBeenCalledTimes(2);
    });

    it("deletes what has arrived when it is cancelled, and goes on with the next file", async () => {
        const server = new FakeServer((_, attempt) => attempt === 1 ? "hold" : "take");

        choose("0123");
        choose("4567", "other.dat");

        await vi.waitFor(() => expect(server.held).toHaveLength(1));
        expect(queue.read().map(item => item.stage)).toEqual(["sending", "waiting"]);

        queue.cancel(only().key);

        await vi.waitFor(() => expect(server.calls).toContain("DELETE t"));
        expect(only().stage).toBe("cancelled");
        await vi.waitFor(() => expect(server.begun).toBe(2));
    });

    it("explains why the machine refused the file", async () => {
        const server = new FakeServer(() => "hold");

        choose("0123");

        await vi.waitFor(() => expect(server.held).toHaveLength(1));

        server.state = "failed";
        server.code = "insufficient_space";
        server.held[0]!.finish(409, refusal("transfer_ended"));

        const refused = {stage: "failed", error: {code: "insufficient_space"}};

        await vi.waitFor(() => expect(only()).toMatchObject(refused), 3000);
    });
});

describe("an upload to an agent that knows no transfers", () => {
    let requests: FakeRequest[];

    beforeEach(() => {
        requests = [];

        network.answer = () => Promise.resolve(reply(409, refusal("transfer_unsupported")));

        FakeRequest.handle = request => {
            requests.push(request);
        };
    });

    it("sends one file at a time, reports progress, and cancels", async () => {
        const files = [new File(["12345678"], "a.bin"), new File(["1"], "b.bin")];

        queue.add({path: "maps", volume: "world"}, files, new Map());

        await vi.waitFor(() => expect(requests).toHaveLength(1));

        expect(Object.fromEntries(requests[0]!.address.searchParams)).toMatchObject({
            path: "maps/a.bin",
            volume: "world",
            replace: "false",
            managed: "false",
            digest: "ef797c8118f02dfb649607dd5d3f8c7623048c9c063d532cc95c5ed7a898a64f",
        });

        requests[0]!.upload.onprogress?.({loaded: 4});

        expect(only()).toMatchObject({stage: "sending", done: 4});
        expect(queue.read()[1]!.stage).toBe("waiting");

        queue.cancel(only().key);

        await vi.waitFor(() => expect(requests).toHaveLength(2));

        requests[1]!.finish(200, {changed: 1});

        await vi.waitFor(() => expect(queue.read().map(item => item.stage)).toEqual(["cancelled", "done"]));
        expect(stored).toHaveBeenCalledOnce();
    });

    it("sends nothing over an existing or managed file until somebody agrees", async () => {
        const entry = {
            kind: "file", size: 1, modifiedAt: "2026-12-01T00:00:00Z", executable: false, mode: 0o644,
            managed: false, drifted: false, rendered: false,
        } as const;

        const entries = new Map([
            ["notes.txt", {...entry, name: "notes.txt"}],
            ["server.yaml", {...entry, name: "server.yaml", managed: true}],
        ]);

        queue.add({path: ""}, [new File(["1"], "notes.txt"), new File(["2"], "server.yaml")], entries);

        expect(queue.read().map(item => (item.error as {code: string}).code)).toEqual(["file_exists", "path_managed"]);
        expect(requests).toHaveLength(0);

        queue.retry(only().key, {replace: true});

        await vi.waitFor(() => expect(requests).toHaveLength(1));
        expect(requests[0]!.address.search).toContain("replace=true&managed=false");
    });
});

it("finds the parts of which something is missing", () => {
    const received = [{offset: 0, size: 4}, {offset: 6, size: 6}, {offset: 16, size: 1}];

    expect(findMissing(17, 4, {received})).toEqual([4, 12]);
    expect(findMissing(17, 4, {received: []})).toEqual([0, 4, 8, 12, 16]);
    expect(findMissing(0, 4, {received: []})).toEqual([]);
});

it("writes digests as the header expects them", () => {
    const digest: string = createHash("sha256").update("part").digest("hex");

    expect(writeDigest(digest)).toBe(`sha-256=:${createHash("sha256").update("part").digest("base64")}:`);
});

it("measures only the last few seconds", () => {
    const now = vi.spyOn(performance, "now");
    const measure = createMeter();

    const rates: readonly number[] = [[0, 0], [1000, 500], [2000, 1000], [20_000, 1000], [21_000, 1500]]
        .map(([at = 0, done = 0]) => {
            now.mockReturnValue(at);

            return measure(done);
        });

    expect(rates).toEqual([0, 500, 500, 0, 500]);

    now.mockRestore();
});
