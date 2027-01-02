import {QueryClient, QueryClientProvider} from "@tanstack/react-query";
import {render, screen, waitFor, within} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type {ReactElement} from "react";
import {beforeEach, describe, expect, it, vi} from "vitest";

import type {Schema} from "@/api/client";
import {RunPage} from "@/features/updates/run-page";
import {SettingsSection} from "@/features/updates/settings-section";
import {StartDialog} from "@/features/updates/start-dialog";
import {ToastProvider} from "@/ui/toast";

type Call = (path: string, request: {readonly body?: unknown}) => Promise<unknown>;

const {get, post, put, navigate} = vi.hoisted(() => ({
    get: vi.fn<Call>(), post: vi.fn<Call>(), put: vi.fn<Call>(), navigate: vi.fn(),
}));

vi.mock("@/api/client", async original => ({
    ...await original<object>(),
    api: {GET: get, POST: post, PUT: put},
}));

vi.mock("@/app/workspace", () => ({
    useWorkspace: () => ({slug: "workspace", principal: {user: {administrator: true}}}),
}));

vi.mock("@tanstack/react-router", () => ({
    Link: () => null, useNavigate: () => navigate, useParams: () => ({runId: "run"}),
}));

const settings: Schema<"UpdateSettings"> = {
    revision: 4, channel: "stable", automatic: "off", timeZone: "UTC", windows: [], batchSize: 2, failureLimit: 1,
    settleSeconds: 60, snapshotDays: 7,
};

const plan: Schema<"UpdatePlan"> = {
    fromVersion: "1.0.0", toVersion: "1.1.0", selection: "all", snapshot: "automatic", serverChanges: true, agents: 3,
    skippedAgents: 0, batches: 3, pendingMigrations: 0, digest: "first", blockers: [], warnings: [], assurances: [],
};

const run: Schema<"UpdateRun"> = {
    id: "run", state: "running", stage: "agents", selection: "all", fromVersion: "1.0.0", toVersion: "1.1.0",
    automatic: false, snapshot: "automatic", batchSize: 1, failureLimit: 1, createdAt: "2027-01-01T00:00:00Z",
    agents: {
        total: 3, pending: 1, running: 1, succeeded: 0, restored: 1, failed: 0, skipped: 0, cancelled: 0,
    },
};

function succeed(data: unknown) {
    return Promise.resolve({data, response: new Response()});
}

function refuse(code: string) {
    return Promise.resolve({
        error: {error: {code, message: "Refused.", requestId: "request"}}, response: new Response(null, {status: 409}),
    });
}

function show(element: ReactElement): void {
    const client = new QueryClient({defaultOptions: {queries: {retry: false}}});

    render(<QueryClientProvider client={client}><ToastProvider>{element}</ToastProvider></QueryClientProvider>);
}

beforeEach(() => {
    for (const call of [get, post, put, navigate]) {
        call.mockReset();
    }
});

describe("update settings", () => {
    it("shows the version of the other person after a conflict and saves with its revision", async () => {
        const user = userEvent.setup();

        get.mockImplementation(() => succeed(settings));

        show(<SettingsSection />);

        await user.click(await screen.findByRole("button", {name: "Change settings"}));

        const dialog = within(await screen.findByRole("dialog"));

        await user.selectOptions(dialog.getByLabelText("Channel"), "alpha");

        get.mockImplementation(() => succeed({...settings, revision: 5, channel: "beta"}));
        put.mockImplementation(() => refuse("update_settings_changed"));

        await user.click(dialog.getByRole("button", {name: "Save settings"}));

        expect(await dialog.findByText(/Somebody else changed these settings first/)).toBeVisible();

        expect(dialog.getByLabelText("Channel")).toHaveValue("beta");

        put.mockImplementation(() => succeed({...settings, revision: 6}));

        await user.click(dialog.getByRole("button", {name: "Save settings"}));
        await waitFor(() => expect(put).toHaveBeenCalledTimes(2));

        expect(put.mock.lastCall?.[1].body).toMatchObject({revision: 5, channel: "beta"});
    });
});

describe("starting an update", () => {
    it("previews again when the plan has changed and starts only the new one", async () => {
        const user = userEvent.setup();

        post.mockImplementationOnce(() => succeed(plan));

        show(<StartDialog selection="all" version="1.1.0" onClose={() => undefined} />);

        await user.click(screen.getByRole("button", {name: "Preview"}));

        post.mockImplementationOnce(() => refuse("update_plan_changed"));
        post.mockImplementationOnce(() => succeed({...plan, agents: 2, digest: "second"}));

        await user.click(await screen.findByRole("button", {name: "Start update"}));

        expect(await screen.findByText(/The outcome changed since you previewed it/)).toBeVisible();
        expect(await screen.findByText(/Machines to update: 2/)).toBeVisible();

        expect(navigate).not.toHaveBeenCalled();

        post.mockImplementationOnce(() => succeed(run));

        await user.click(screen.getByRole("button", {name: "Start update"}));
        await waitFor(() => expect(navigate).toHaveBeenCalledOnce());

        expect(post.mock.lastCall?.[0]).toBe("/updates/runs");
        expect(post.mock.lastCall?.[1].body).toMatchObject({version: "1.1.0", digest: "second"});
    });
});

describe("controls of a run", () => {
    function serve(current: Schema<"UpdateRun">): void {
        get.mockImplementation(path => succeed(path === "/updates/runs/{runId}" ? current : {items: []}));

        post.mockImplementation(() => succeed(current));

        show(<RunPage />);
    }

    it.each([["Pause", "pause"], ["Cancel update", "cancel"]])("%s of a running update", async (name, action) => {
        const user = userEvent.setup();

        serve(run);

        await user.click(await screen.findByRole("button", {name}));

        if (action === "cancel") {
            await user.click(await screen.findByRole("button", {name: "Cancel the update"}));
        }

        await waitFor(() => expect(post).toHaveBeenCalledOnce());

        expect(post.mock.lastCall?.[0]).toBe(`/updates/runs/{runId}/${action}`);
        expect(screen.queryByRole("button", {name: "Resume"})).toBeNull();
    });

    it("resumes a stopped update and tries failed agents again when asked", async () => {
        const user = userEvent.setup();

        serve({...run, state: "stopped"});

        await user.click(await screen.findByLabelText("Try failed machines again"));
        await user.click(screen.getByRole("button", {name: "Resume"}));
        await waitFor(() => expect(post).toHaveBeenCalledOnce());

        expect(post.mock.lastCall?.[0]).toBe("/updates/runs/{runId}/resume");
        expect(post.mock.lastCall?.[1].body).toEqual({retryFailed: true});
    });
});
