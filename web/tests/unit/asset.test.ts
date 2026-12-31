// @vitest-environment node
import {createHash} from "node:crypto";

import {afterEach, describe, expect, it, vi} from "vitest";

import {ApiError} from "@/api/client";
import {checkName, suggestName, uploadAsset, type Progress} from "@/features/assets/asset-upload";

// The client captures both when it is imported. Node's Request also refuses relative addresses.
const network = vi.hoisted(() => {
    const Native = globalThis.Request;
    const hooks = {answer: ({url}: Request): Promise<Response> => Promise.reject(new Error(`No server for ${url}.`))};

    globalThis.fetch = (input, options) =>
        hooks.answer(input instanceof Native ? input : new Request(input, options));

    globalThis.Request = class extends Native {
        public constructor(input: RequestInfo | URL, options?: RequestInit) {
            super(typeof input === "string" ? new URL(input, "http://runtime.test") : input, options);
        }
    };

    return hooks;
});

const PART_SIZE = 4;

const content = new TextEncoder().encode("0123456789");

function reply(status: number, body: unknown): Response {
    return new Response(JSON.stringify(body), {status, headers: {"Content-Type": "application/json"}});
}

function fail(status: number, code: string): Response {
    return reply(status, {error: {code, message: code, requestId: "r"}});
}

/** A server that keeps what it received, with one hook that can interfere before a request is handled. */
function serve(interfere: (request: Request, received: number) => Response | "lost" | undefined, start = 0) {
    let stored: Uint8Array = content.slice(0, start);

    const describeUpload = () => ({
        id: "upload", size: content.length, partSize: PART_SIZE, received: stored.length,
    });

    const calls: string[] = [];
    const digests: string[] = [];

    network.answer = async request => {
        request.signal.throwIfAborted();

        const address = new URL(request.url);

        calls.push(`${request.method} ${address.pathname.split("/").at(-1)}${address.search}`);

        const verdict = interfere(request, stored.length);

        if (verdict instanceof Response) {
            return verdict;
        }

        if (request.method === "PUT") {
            if (Number(address.searchParams.get("offset")) !== stored.length) {
                return fail(409, "upload_offset");
            }

            const part = new Uint8Array(await request.arrayBuffer());

            stored = new Uint8Array([...stored, ...part]);

            if (verdict === "lost") {
                throw new TypeError("Failed to fetch");
            }

            return reply(200, describeUpload());
        }

        if (address.pathname.endsWith("/complete")) {
            return reply(201, {assetId: "asset", version: 1});
        }

        if (request.method === "POST") {
            digests.push((await request.json() as {digest: string}).digest);
        }

        return reply(request.method === "POST" ? 201 : 200, describeUpload());
    };

    return {calls, digests, read: () => stored};
}

function start(report: (progress: Progress) => void = () => undefined, signal = new AbortController().signal) {
    return uploadAsset("w", new Blob([content]), {scopeId: "s", name: "plugin.jar", label: ""}, report, signal);
}

afterEach(() => vi.useRealTimers());

describe("uploadAsset", () => {
    it("sends every part in order and declares the digest of the whole file", async () => {
        const server = serve(() => undefined);
        const seen: Progress[] = [];

        await expect(start(progress => seen.push(progress))).resolves.toMatchObject({version: 1});

        expect(server.read()).toEqual(content);
        expect(server.digests).toEqual([createHash("sha256").update(content).digest("hex")]);
        expect(server.calls.filter(call => call.startsWith("PUT"))).toHaveLength(3);
        expect(seen.at(-1)).toEqual({stage: "finishing", done: 10, total: 10});
    });

    it("waits for a server that is still finishing the object", async () => {
        vi.useFakeTimers().setTimerTickMode("nextTimerAsync");

        let refusals = 0;

        serve(request => request.url.endsWith("/complete") && refusals++ < 6 ? fail(409, "upload_busy") : undefined);

        await expect(start()).resolves.toMatchObject({version: 1});

        expect(refusals).toBe(7);
    });

    it("continues where an earlier upload stopped", async () => {
        const server = serve(() => undefined, 8);

        await start();

        expect(server.calls.filter(call => call.startsWith("PUT"))).toEqual(["PUT content?offset=8"]);
        expect(server.read()).toEqual(content);
    });

    it("does not store a part twice when its answer is lost", async () => {
        vi.useFakeTimers().setTimerTickMode("nextTimerAsync");

        let lost = false;

        const server = serve((request, received) => {
            if (request.method === "PUT" && received === 4 && !lost) {
                lost = true;

                return "lost";
            }

            return undefined;
        });

        await start();

        expect(lost).toBe(true);
        expect(server.read()).toEqual(content);
    });

    it("stops at a refusal and at a cancellation", async () => {
        serve(request => request.method === "PUT" ? fail(413, "asset_too_large") : undefined);

        await expect(start()).rejects.toBeInstanceOf(ApiError);

        const controller = new AbortController();
        const server = serve(() => undefined);

        await expect(start(({stage}) => stage === "reading" && controller.abort(), controller.signal))
            .rejects.toMatchObject({name: "AbortError"});

        expect(server.calls).not.toContain("POST complete");
    });
});

describe("uploads straight to storage", () => {
    /** An API and a store that receive the same content in parts of four bytes. */
    function serveStore(refuse: (offset: number, attempt: number) => Response | "blocked" | undefined, held: number[]) {
        const parts = new Map<number, Uint8Array>(held.map(offset => [offset, content.slice(offset, offset + 4)]));
        const attempts = new Map<number, number>();
        const relayed: number[] = [];
        const received = (): number => [0, 4, 8].find(offset => !parts.has(offset)) ?? content.length;

        network.answer = async request => {
            request.signal.throwIfAborted();

            const address = new URL(request.url);
            const offset = Number(address.searchParams.get("offset"));
            const last = address.pathname.split("/").at(-1);

            const upload = {
                id: "upload", size: content.length, partSize: PART_SIZE, received: received(), direct: true,
            };

            if (address.host === "store.test") {
                const part = new Uint8Array(await request.arrayBuffer());
                const attempt = (attempts.get(offset) ?? 0) + 1;

                attempts.set(offset, attempt);

                expect(request.headers.get("Content-MD5")).toBe(createHash("md5").update(part).digest("base64"));
                expect(request.credentials).toBe("omit");

                const verdict = refuse(offset, attempt);

                if (verdict === "blocked") {
                    throw new TypeError("Failed to fetch");
                }

                if (verdict === undefined) {
                    parts.set(offset, part);
                }

                return verdict ?? new Response(null, {status: 200});
            }

            switch (last) {
                case "parts":
                    return reply(200, {received: [...parts.keys()].map(start => ({offset: start, size: 4}))});
                case "addresses": {
                    const {parts: wanted} = await request.json() as {parts: {offset: number; digest: string}[]};

                    return reply(200, {
                        held: [],
                        expiresAt: "2026-12-31T00:00:00Z",
                        items: wanted.map(item => ({
                            offset: item.offset,
                            size: Math.min(4, content.length - item.offset),
                            url: `https://store.test/bucket?offset=${item.offset}`,
                            headers: {"Content-MD5": item.digest, "Content-Length": "4"},
                        })),
                    });
                }
                case "content":
                    relayed.push(offset);
                    parts.set(offset, new Uint8Array(await request.arrayBuffer()));

                    return reply(200, {...upload, received: received()});
                case "complete":
                    return reply(201, {assetId: "asset", version: 1, verification: "declared"});
                default:
                    return reply(200, upload);
            }
        };

        const read = () => new Uint8Array([0, 4, 8].flatMap(offset => [...parts.get(offset) ?? []]));

        return {attempts, relayed, read};
    }

    it("sends only what storage lacks and replaces an expired address", async () => {
        vi.useFakeTimers().setTimerTickMode("nextTimerAsync");

        const store = serveStore(
            (offset, attempt) => offset === 8 && attempt === 1 ? new Response(null, {status: 403}) : undefined,
            [0],
        );

        await expect(start()).resolves.toMatchObject({verification: "declared"});

        expect(store.read()).toEqual(content);
        expect([...store.attempts].sort()).toEqual([[4, 1], [8, 2]]);
        expect(store.relayed).toEqual([]);
    });

    it("goes through the server when the browser cannot reach storage", async () => {
        vi.useFakeTimers().setTimerTickMode("nextTimerAsync");

        const store = serveStore(() => "blocked", []);

        await expect(start()).resolves.toMatchObject({version: 1});

        expect(store.read()).toEqual(content);
        expect(store.relayed).toEqual([0, 4, 8]);
    });

    it("stops at a cancellation without falling back", async () => {
        const controller = new AbortController();

        const store = serveStore(() => {
            controller.abort();

            return "blocked";
        }, []);

        await expect(start(undefined, controller.signal)).rejects.toMatchObject({name: "AbortError"});

        expect(store.relayed).toEqual([]);
    });
});

describe("asset names", () => {
    it("turns a file name into one the server accepts", () => {
        expect(suggestName("My plugin (2).jar")).toBe("My-plugin-2-.jar");
        expect(checkName(suggestName("_world.zip"))).toBeUndefined();
        expect(checkName("../plugin.jar")).toBeDefined();
    });
});
