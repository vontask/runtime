// @vitest-environment node
import {createHash} from "node:crypto";

import {afterEach, describe, expect, it, vi} from "vitest";

import {ApiError} from "@/api/client";
import {checkName, suggestName, uploadAsset, type Progress} from "@/features/assets/asset-upload";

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

describe("asset names", () => {
    it("turns a file name into one the server accepts", () => {
        expect(suggestName("My plugin (2).jar")).toBe("My-plugin-2-.jar");
        expect(checkName(suggestName("_world.zip"))).toBeUndefined();
        expect(checkName("../plugin.jar")).toBeDefined();
    });
});
