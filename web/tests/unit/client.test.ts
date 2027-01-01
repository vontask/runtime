// @vitest-environment node
import {describe, expect, it, vi} from "vitest";

import {ApiError, collect, createKey, settle, unwrap} from "@/api/client";

function answer(status: number, error?: unknown): Promise<{error?: unknown; response: Response}> {
    return Promise.resolve({error, response: new Response(null, {status})});
}

describe("unwrap", () => {
    it("carries the structured error", async () => {
        const body = {error: {code: "conflict", message: "Changed.", requestId: "r1", details: {revision: 4}}};

        await expect(unwrap(answer(409, body))).rejects.toMatchObject({
            code: "conflict",
            message: "Changed.",
            status: 409,
            requestId: "r1",
            details: {revision: 4},
        });
    });

    it("treats an unexplained server failure as unreachable", async () => {
        await expect(unwrap(answer(502, "<html>Bad gateway</html>"))).rejects.toMatchObject({code: "unreachable"});
        await expect(unwrap(answer(404, "nothing"))).rejects.toMatchObject({code: "unexpected", status: 404});
    });

    it("rejects a successful response without the promised body", async () => {
        await expect(unwrap(answer(200))).rejects.toBeInstanceOf(ApiError);
        await expect(settle(answer(204))).resolves.toBeUndefined();
    });

    it("reports a network failure but passes on a cancellation", async () => {
        const aborted = new DOMException("Stopped", "AbortError");

        await expect(settle(Promise.reject(new TypeError("Failed to fetch")))).rejects.toMatchObject({
            code: "unreachable",
            status: 0,
        });

        await expect(settle(Promise.reject(aborted))).rejects.toBe(aborted);
    });
});

describe("collect", () => {
    it("follows cursors until the last page", async () => {
        const load = vi.fn((cursor?: string) => Promise.resolve(cursor === undefined
            ? {items: [1, 2], nextCursor: "next"}
            : {items: [3]}));

        await expect(collect(load)).resolves.toEqual([1, 2, 3]);
        expect(load.mock.calls).toEqual([[undefined], ["next"]]);
    });

    it("fails instead of returning a partial list when the cursor never ends", async () => {
        await expect(collect(() => Promise.resolve({items: [1], nextCursor: "again"})))
            .rejects.toMatchObject({code: "too_many_pages"});
    });
});

it("creates distinct idempotency keys", () => {
    expect(createKey()).toMatch(/^[0-9a-f]{32}$/);
    expect(createKey()).not.toBe(createKey());
});
