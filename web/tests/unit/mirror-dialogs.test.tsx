import {QueryClient, QueryClientProvider} from "@tanstack/react-query";
import {render, screen, waitFor, within} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type {ReactElement} from "react";
import {beforeEach, describe, expect, it, vi} from "vitest";

import type {Schema} from "@/api/client";
import type {ProposalSubject} from "@/features/governance/propose-dialog";
import {MirrorPanel} from "@/features/mirror/mirror-panel";
import {Page} from "@/ui/page";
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

vi.mock("@/app/workspace", () => ({useWorkspace: () => ({id: "w1", slug: "main", can: () => true})}));
vi.mock("@/features/mirror/recovery-list", () => ({RecoveryList: () => null}));

vi.mock("@/features/governance/propose-dialog", async original => ({
    ...await original<object>(),
    ProposeDialog: ({subject, note}: {readonly subject: ProposalSubject; readonly note?: string}): ReactElement => (
        <div role="dialog" aria-label="Proposal">{JSON.stringify(subject)}<p>{note}</p></div>
    ),
}));

interface Sent {
    readonly method: string;
    readonly path: string;
    readonly body: unknown;
}

const https = {
    id: "m1",
    url: "https://git.example.com/mirror.git",
    branch: "main",
    enabled: true,
    state: "current",
    credential: {kind: "token", username: "bot"},
    hostKeys: [],
    includeAllowed: false,
    publishedRevision: 4,
    mirroredRevision: 4,
    pendingRevisions: 0,
    withheldEntries: 0,
    attempts: 0,
} as unknown as Schema<"Mirror">;

const sent: Sent[] = [];

let stored: Schema<"Mirror">;
let refusal: {readonly status: number; readonly code: string} | undefined;

function answer(status: number, body?: unknown): Response {
    return new Response(body === undefined ? null : JSON.stringify(body), {
        status, headers: {"Content-Type": "application/json"},
    });
}

async function serve(request: Request): Promise<Response> {
    const path = new URL(request.url).pathname.replace("/api/v1", "");

    if (path === "/me/security") {
        return answer(200, {fresh: true});
    }

    if (request.method === "GET") {
        return answer(200, stored);
    }

    const text = await request.text();

    sent.push({method: request.method, path, body: text === "" ? undefined : JSON.parse(text)});

    if (refusal !== undefined) {
        return answer(refusal.status, {error: {code: refusal.code, message: "Refused.", requestId: "r1"}});
    }

    return request.method === "DELETE" ? answer(204) : answer(200, stored);
}

async function open(button: string): Promise<HTMLElement> {
    const client = new QueryClient({defaultOptions: {queries: {retry: false}}});

    render(
        <QueryClientProvider client={client}>
            <ToastProvider><Page title="Git mirror"><MirrorPanel /></Page></ToastProvider>
        </QueryClientProvider>,
    );

    if (["Change", "Delete", "Disable"].includes(button)) {
        await userEvent.click(await screen.findByRole("button", {name: "Mirror actions"}));
        await userEvent.click(await screen.findByRole("menuitem", {name: button}));
    } else {
        await userEvent.click(await screen.findByRole("button", {name: button}));
    }

    return screen.findByRole("dialog");
}

beforeEach(() => {
    sent.length = 0;
    stored = https;
    refusal = undefined;

    network.answer = serve;
});

describe("the edit dialog", () => {
    it("asks for a new token with a new address and sends both", async () => {
        const dialog = within(await open("Change"));
        const address = dialog.getByLabelText("Repository address");

        expect(dialog.getByRole("button", {name: "Save changes"})).toBeDisabled();

        await userEvent.clear(address);
        await userEvent.type(address, "https://other.example.com/mirror.git");

        expect(dialog.getByRole("button", {name: "Save changes"})).toBeDisabled();

        await userEvent.type(dialog.getByLabelText("Access token"), "new-token");
        await userEvent.click(dialog.getByRole("button", {name: "Save changes"}));
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

        expect(sent).toEqual([{
            method: "PATCH", path: "/workspaces/w1/mirror",
            body: {
                url: "https://other.example.com/mirror.git",
                credential: {kind: "token", token: "new-token", username: "bot"},
            },
        }]);
    });

    it("proposes a redirection without the credential", async () => {
        refusal = {status: 403, code: "approval_required"};

        const dialog = within(await open("Change"));
        const address = dialog.getByLabelText("Repository address");

        await userEvent.clear(address);
        await userEvent.type(address, "https://other.example.com/mirror.git");
        await userEvent.type(dialog.getByLabelText("Access token"), "new-token");
        await userEvent.click(dialog.getByRole("button", {name: "Save changes"}));

        const proposal = await screen.findByRole("dialog", {name: "Proposal"});

        expect(proposal).toHaveTextContent('"mirror":{"url":"https://other.example.com/mirror.git"}');
        expect(proposal).toHaveTextContent("Enter it again once the change has been applied.");
        expect(document.body.innerHTML).not.toContain("new-token");
    });

    it("sends only the credential that an approved redirection still needs", async () => {
        const {credential: _discarded, ...rest} = https;

        stored = {...rest, state: "credential_required"};

        const dialog = within(await open("Enter the credential"));

        await userEvent.type(dialog.getByLabelText("Access token"), "new-token");
        await userEvent.click(dialog.getByRole("button", {name: "Save changes"}));
        await waitFor(() => expect(sent).toHaveLength(1));

        expect(sent[0]!.body).toEqual({credential: {kind: "token", token: "new-token"}});
    });
});

describe("the delete dialog", () => {
    it("deletes only after a confirmation", async () => {
        const dialog = within(await open("Delete"));

        expect(sent).toEqual([]);

        await userEvent.click(dialog.getByRole("button", {name: "Delete mirror"}));
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

        expect(sent).toEqual([{method: "DELETE", path: "/workspaces/w1/mirror", body: undefined}]);
    });

    it("offers a proposal where a policy requires one", async () => {
        refusal = {status: 403, code: "approval_required"};

        const dialog = within(await open("Delete"));

        await userEvent.click(dialog.getByRole("button", {name: "Delete mirror"}));

        expect(await screen.findByRole("dialog", {name: "Proposal"})).toHaveTextContent('"action":"mirror.delete"');
    });
});

describe("the accept dialog", () => {
    const commit = "4f2a9c1d7b3e8a605c94d1f27ab6e0385d9c4a71";

    beforeEach(() => {
        stored = {
            ...https,
            state: "diverged",
            divergence: {code: "foreign_commits", commit, acceptable: true, detectedAt: "2026-11-30T04:20:00Z"},
        };
    });

    it("names the commit that the reader has seen", async () => {
        const dialog = within(await open("Accept and continue"));

        expect(dialog.getByText(commit)).toBeInTheDocument();

        await userEvent.click(dialog.getByRole("button", {name: "Accept and continue"}));
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

        expect(sent).toEqual([{method: "POST", path: "/workspaces/w1/mirror/accept", body: {commit}}]);
    });

    it("shows the new end of a branch that has moved", async () => {
        const dialog = within(await open("Accept and continue"));
        const moved = "b".repeat(40);

        refusal = {status: 409, code: "mirror_moved"};
        stored = {...stored, divergence: {...stored.divergence!, commit: moved}};

        await userEvent.click(dialog.getByRole("button", {name: "Accept and continue"}));

        expect(await dialog.findByText(moved)).toBeInTheDocument();
        expect(dialog.getByText("Refused.")).toBeInTheDocument();
    });
});
