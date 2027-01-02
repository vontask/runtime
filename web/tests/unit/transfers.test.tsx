import {QueryClient, QueryClientProvider} from "@tanstack/react-query";
import {render, screen, waitFor, within} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type {ReactElement, ReactNode} from "react";
import {beforeEach, describe, expect, it, vi} from "vitest";

import type {Schema} from "@/api/client";
import {DownloadList, useDownloads} from "@/features/sessions/file-download";
import {describeProgress, explainTransfer, nameTransfer} from "@/features/transfers/transfer-text";
import {TransfersPage} from "@/features/transfers/transfers-page";
import {ToastProvider} from "@/ui/toast";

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

vi.mock("@/app/workspace", () => ({
    useWorkspace: () => ({
        id: "w",
        slug: "tidewater",
        principal: {kind: "user", id: "a", name: "Wren"},
        holds: () => true,
        can: () => true,
        environment: undefined,
    }),
}));

vi.mock("@tanstack/react-router", async original => ({
    ...await original<object>(),
    Link: ({children}: {children: ReactNode}) => <a href="/">{children}</a>,
    useMatches: () => [],
}));

type Transfer = Schema<"Transfer">;

function build(id: string, extra: Partial<Transfer> = {}): Transfer {
    return {
        id,
        purpose: "download",
        state: "running",
        route: "relay",
        source: {kind: "instance", instanceId: "i", path: `maps/${id}.dat`},
        target: {kind: "client"},
        size: 1000,
        partSize: 100,
        received: 250,
        rate: 10,
        author: {kind: "user", id: "a", name: "Wren"},
        createdAt: "2026-12-01T00:00:00Z",
        expiresAt: "2026-12-02T00:00:00Z",
        ...extra,
    };
}

let transfers: Transfer[];
let calls: string[];

function reply(status: number, body: unknown): Response {
    return new Response(status === 204 ? undefined : JSON.stringify(body), {
        status,
        headers: {"Content-Type": "application/json"},
    });
}

function change(id: string, state: Transfer["state"]): Transfer {
    const changed: Transfer = {...transfers.find(item => item.id === id)!, state};

    transfers = transfers.map(item => item.id === id ? changed : item);

    return changed;
}

beforeEach(() => {
    transfers = [];
    calls = [];

    network.answer = request => {
        const {pathname, searchParams} = new URL(request.url);
        const [, id = "", step] = pathname.split("/transfers")[1]?.split("/") ?? [];

        calls.push(`${request.method} ${pathname.split("/").slice(5).join("/")}`);

        if (pathname.endsWith("/instances")) {
            return Promise.resolve(reply(200, {items: [{id: "i", name: "lobby-1"}]}));
        }

        if (request.method === "DELETE") {
            change(id, "cancelled");

            return Promise.resolve(reply(204, undefined));
        }

        if (step !== undefined) {
            return Promise.resolve(reply(200, change(id, step === "pause" ? "paused" : "running")));
        }

        if (id !== "") {
            return Promise.resolve(reply(200, transfers.find(item => item.id === id)));
        }

        const states: readonly string[] = searchParams.getAll("state");

        const items = transfers.filter(({state}) => states.length === 0
            ? searchParams.has("finished") || !["succeeded", "failed", "cancelled", "expired"].includes(state)
            : states.includes(state));

        return Promise.resolve(reply(200, {items}));
    };
});

function show(content: ReactElement): void {
    const client = new QueryClient({defaultOptions: {queries: {retry: false}}});

    render(<QueryClientProvider client={client}><ToastProvider>{content}</ToastProvider></QueryClientProvider>);
}

describe("the transfers page", () => {
    it("filters by state, and pauses, resumes, and cancels", async () => {
        const user = userEvent.setup();

        transfers = [
            build("world"),
            build("old", {state: "failed", code: "source_changed"}),
            build("done", {state: "succeeded", digest: "ab".repeat(32)}),
        ];

        show(<TransfersPage />);

        expect(await screen.findByText("maps/world.dat")).toBeVisible();
        expect(screen.queryByText("maps/old.dat")).toBeNull();
        expect(await screen.findByText("lobby-1")).toBeVisible();

        expect(screen.getByRole("progressbar", {name: "Progress of maps/world.dat"}))
            .toHaveAttribute("aria-valuenow", "25");

        await user.click(screen.getByRole("button", {name: "Pause maps/world.dat"}));
        await user.click(await screen.findByRole("button", {name: "Resume maps/world.dat"}));
        await user.click(await screen.findByRole("button", {name: "Cancel maps/world.dat"}));

        expect(calls, "a question comes first").not.toContain("DELETE transfers/world");

        await user.click(within(screen.getByRole("dialog")).getByRole("button", {name: "Cancel transfer"}));

        expect(await screen.findByText("Nothing is being transferred")).toBeVisible();

        await user.selectOptions(screen.getByRole("combobox", {name: "State"}), "Failed");

        expect(await screen.findByText(/The file changed while it was read/)).toBeVisible();
        expect(screen.queryByRole("button", {name: /^Cancel/})).toBeNull();

        await user.selectOptions(screen.getByRole("combobox", {name: "State"}), "Completed");

        expect(await screen.findByText("abababababab")).toBeVisible();
    });

    it("says so when the list cannot be loaded", async () => {
        network.answer = () => Promise.resolve(reply(503, {}));

        show(<TransfersPage />);

        expect(await screen.findByRole("alert")).toHaveTextContent("isn't answering");
    });
});

function Downloads({snapshot}: {readonly snapshot: boolean}): ReactElement {
    const downloads = useDownloads("i");

    return (
        <>
            <button type="button" onClick={() => downloads.start({path: "a/b.log", volume: undefined, snapshot})}>
                Start
            </button>
            <DownloadList instanceId="i" downloads={downloads} />
        </>
    );
}

describe("a download", () => {
    const saved: string[] = [];

    beforeEach(() => {
        saved.length = 0;

        vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
            saved.push(new URL(this.href).pathname + new URL(this.href).search);
        });
    });

    it("starts once the machine has described the file, and offers a snapshot when the file has changed", async () => {
        const user = userEvent.setup();
        const answer = network.answer;
        const bodies: unknown[] = [];

        network.answer = async request => {
            if (request.method !== "POST" || !request.url.endsWith("/files/transfers")) {
                return answer(request);
            }

            const source = {kind: "instance", instanceId: "i", path: "a/b.log"} as const;
            const begun: Transfer = build(`log-${bodies.length}`, {source});

            bodies.push(await request.json());
            transfers = [begun, ...transfers];

            return reply(201, begun);
        };

        show(<Downloads snapshot={false} />);

        await user.click(screen.getByRole("button", {name: "Start"}));
        await waitFor(() => expect(saved).toEqual(["/api/v1/workspaces/w/transfers/log-0/content"]));

        transfers = [{...transfers[0]!, state: "failed", code: "source_changed"}];

        await user.click(await screen.findByRole("button", {name: "Download a snapshot of a/b.log"}, {timeout: 4000}));
        await waitFor(() => expect(saved).toHaveLength(2));

        expect(bodies).toEqual([
            {direction: "download", path: "a/b.log", archive: false, snapshot: false},
            {direction: "download", path: "a/b.log", archive: false, snapshot: true},
        ]);
    }, 10_000);

    it.each([
        [false, ["/api/v1/workspaces/w/instances/i/files/content?path=a%2Fb.log"]],
        [true, []],
    ])("reads the file directly from an old agent, unless a snapshot is needed (%s)", async (snapshot, addresses) => {
        const answer = network.answer;

        network.answer = request => request.method === "POST"
            ? Promise.resolve(reply(409, {error: {code: "transfer_unsupported", message: "No.", requestId: "r"}}))
            : answer(request);

        show(<Downloads snapshot={snapshot} />);

        await userEvent.click(screen.getByRole("button", {name: "Start"}));

        if (snapshot) {
            expect((await screen.findAllByText(/too old for this/))[0]).toBeVisible();
        }

        await waitFor(() => expect(saved).toEqual(addresses));
    });
});

describe("the words for a transfer", () => {
    it("names files and archives", () => {
        const target = {kind: "client"} as const;

        expect(nameTransfer(build("a"))).toBe("maps/a.dat");
        expect(nameTransfer({target, source: {kind: "instance", path: "logs", archive: true}})).toBe("logs.tar.gz");
        expect(nameTransfer({target, source: {kind: "instance", path: ".", archive: true}})).toContain("All files");
        expect(nameTransfer({source: target, target: {kind: "storage", path: "plugin.jar"}})).toBe("plugin.jar");
    });

    it("describes progress with and without a size", () => {
        expect(describeProgress({done: 1024, size: 2048, rate: 0})).toBe("1 KiB of 2 KiB");
        expect(describeProgress({done: 1024, size: 124_928, rate: 1024})).toBe("1 KiB of 122 KiB, 1 KiB/s, 3 min left");
        expect(describeProgress({done: 1024, size: undefined, rate: 512})).toBe("1 KiB, 512 B/s");
    });

    it("explains why nothing moves, and why a transfer ended", () => {
        expect(explainTransfer(build("a", {state: "waiting", reason: "insufficient_space"}))).toContain("free space");
        expect(explainTransfer(build("a", {state: "failed", code: "brand_new"}))).toContain("brand_new");
        expect(explainTransfer(build("a"))).toBeUndefined();
    });
});
