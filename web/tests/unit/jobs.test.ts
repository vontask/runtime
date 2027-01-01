// @vitest-environment node
import {afterEach, beforeEach, describe, expect, it, vi} from "vitest";

import {
    describeStage,
    explainEnd,
    isNotable,
    measureJob,
    nameJob,
    runJob,
    titleJob,
    type FileJob,
} from "@/features/sessions/file-job";

const send = vi.hoisted(() => {
    const mock = vi.fn<(request: Request) => Promise<Response>>();

    // The client keeps both when it is created, and Node accepts no address without a host.
    vi.stubGlobal("fetch", mock);

    vi.stubGlobal("Request", class extends Request {
        public constructor(input: string, options?: RequestInit) {
            super(new URL(input, "https://runtime.example.com"), options);
        }
    });

    return mock;
});

const START = Date.parse("2027-01-02T03:00:00Z");

const job: FileJob = {
    id: "job",
    instanceId: "instance",
    applicationId: "application",
    environmentId: "environment",
    agentId: "agent",
    action: "copy",
    state: "running",
    phase: "preparing",
    cancelling: false,
    connected: true,
    path: "world",
    target: "backup",
    replace: false,
    managed: false,
    concealed: false,
    items: 2,
    bytes: 1024,
    changed: 0,
    skipped: 0,
    partial: false,
    author: {kind: "user", name: "Ada"},
    createdAt: new Date(START).toISOString(),
    expiresAt: new Date(START + 86_400_000).toISOString(),
};

const ended: FileJob = {...job, state: "succeeded", finishedAt: new Date(START + 60_000).toISOString()};

describe("a file job", () => {
    it("is named by what it works on", () => {
        expect(titleJob(job)).toBe("Copy world to backup");

        expect(titleJob({...job, action: "compress", paths: ["a", "b"], target: "c.zip"}))
            .toBe("Compress 2 entries into c.zip");

        expect(nameJob({...job, concealed: true})).toBe("protected files");

        expect(nameJob({...job, action: "fetch", path: "", source: "https://example.com"}))
            .toBe("https://example.com");
    });

    it("tells contact, cancelling, and a partial end apart", () => {
        expect(describeStage({...job, connected: false})[1]).toBe("Waiting for the agent");
        expect(describeStage({...job, connected: false, cancelling: true})[1]).toBe("Cancels when the agent returns");
        expect(describeStage({...job, cancelling: true, phase: "restoring"})[1]).toBe("Putting the rest back");
        expect(describeStage({...job, action: "delete", phase: "erasing"})[1]).toBe("Deleting");
        expect(describeStage({...ended, state: "cancelled", partial: true})[1]).toBe("Cancelled, partly done");
    });

    it("measures deletions by entries and everything else by content", () => {
        const counted = {...job, totalItems: 8, totalBytes: 4096};

        expect(measureJob(counted)).toMatchObject({done: 1024, size: 4096});
        expect(measureJob({...counted, action: "delete"})).toMatchObject({done: 2, size: 8});
        expect(measureJob(job).size).toBeUndefined();
    });

    it("explains only an end without success", () => {
        expect(explainEnd(job)).toBeUndefined();
        expect(explainEnd(ended)).toBeUndefined();
        expect(explainEnd({...ended, state: "cancelled"})).toBeUndefined();

        expect(explainEnd({...ended, action: "delete", state: "cancelled", partial: true}))
            .toBe("Some entries are gone, and the rest is back in place.");

        expect(explainEnd({...ended, state: "failed", code: "not_started"})).toBeTruthy();
    });

    it("is worth showing afterwards only if it took long and ended recently", () => {
        expect(isNotable(job, START)).toBe(false);
        expect(isNotable(ended, START)).toBe(true);
        expect(isNotable(ended, START + 120_000)).toBe(false);
        expect(isNotable({...ended, finishedAt: new Date(START + 400).toISOString()}, START)).toBe(false);
    });
});

describe("starting a file job", () => {
    const place = {workspaceId: "workspace", instanceId: "instance", volume: undefined};
    const body = {action: "copy", path: "world", target: "backup"} as const;

    beforeEach(() => {
        vi.useFakeTimers();
    });

    afterEach(() => {
        send.mockReset();
        vi.useRealTimers();
    });

    function answer(value: unknown, status = 200): Response {
        return new Response(JSON.stringify(value), {status, headers: {"Content-Type": "application/json"}});
    }

    it("repeats a lost answer with the same key", async () => {
        send.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValueOnce(answer(ended, 202));

        await expect(runJob(place, body)).resolves.toMatchObject({state: "succeeded"});

        const keys = send.mock.calls.map(([request]) => request.headers.get("Idempotency-Key"));

        expect(keys).toHaveLength(2);
        expect(keys[0]).toBeTruthy();
        expect(keys[1]).toBe(keys[0]);
    });

    it("returns a job that still works after a moment", async () => {
        send.mockImplementation(() => Promise.resolve(answer(job)));

        const running = runJob(place, body);

        await vi.advanceTimersByTimeAsync(5000);
        await expect(running).resolves.toMatchObject({state: "running"});
    });

    it("throws when the job fails at once", async () => {
        send.mockResolvedValueOnce(answer(job, 202))
            .mockResolvedValueOnce(answer({...ended, state: "failed", code: "file_exists", message: "Taken."}));

        const outcome = expect(runJob(place, body)).rejects.toMatchObject({code: "file_exists"});

        await vi.advanceTimersByTimeAsync(1000);
        await outcome;
    });
});
