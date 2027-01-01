import {QueryClient, QueryClientProvider} from "@tanstack/react-query";
import {render, screen, waitFor} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {beforeEach, describe, expect, it, vi} from "vitest";

import {buildTree, type Place} from "@/api/access";
import type {Schema} from "@/api/client";
import {listChoices, listPlaces, writeItems, type Credential} from "@/features/loop/credential-choices";
import {CredentialDialog} from "@/features/loop/credential-dialog";
import type {LiveChange} from "@/features/loop/loop-text";
import {ToastProvider} from "@/ui/toast";

const post = vi.hoisted(() => vi.fn<(path: string, request: {readonly body: unknown}) => Promise<unknown>>());

const {nodes} = buildTree([
    {id: "root", kind: "root", slug: "root", name: "Workspace", path: "/", includes: false, createdAt: ""},
    {
        id: "app", parentId: "root", kind: "application", slug: "app", name: "App", path: "/app", includes: false,
        createdAt: "",
    },
]);

const findScope = (scopeId: string) => nodes.get(scopeId);

vi.mock("@/api/client", async original => ({
    ...await original<object>(),
    api: {POST: post, GET: () => Promise.resolve({data: {items: []}, response: new Response()})},
}));

vi.mock("@/app/workspace", () => ({
    useWorkspace: () => ({
        id: "workspace", slug: "workspace", can: () => true, holds: () => true, findScope,
        findEnvironment: () => ({name: "Production"}),
    }),
}));

vi.mock("@/features/fleet/scope-link", () => ({ScopeLink: () => null}));

const credential: Credential = {
    key: ["database", "password"], reason: "credential", decisions: ["adopt", "map", "except"], hiddenUses: 0,
    name: "database.password", place: {scopeId: "app", environmentId: "production"},
};

const change = {
    id: "change", applicationId: "app", environmentId: "production", path: "config.yaml", form: "patch", digest: "a",
    instanceName: "app-1",
} as LiveChange;

/** Grants permissions of the form "permission@scope" everywhere, or "permission@scope/environment" in one. */
function grant(...granted: readonly string[]) {
    const held: ReadonlySet<string> = new Set(granted);

    return {
        can: (permission: string, {scopeId, environmentId}: Place = {}) => held.has(`${permission}@${scopeId}`)
            || held.has(`${permission}@${scopeId}/${environmentId}`),
        holds: (permission: string) => granted.some(item => item.startsWith(`${permission}@`)),
        findScope,
    };
}

describe("choices", () => {
    it("offers only what the viewer may decide", () => {
        expect(listChoices(credential, change, grant())).toEqual([]);
        expect(listChoices(credential, change, grant("secret.write@app"))).toEqual([]);

        expect(listChoices(credential, change, grant("config.write@app", "secret.write@app/production")))
            .toEqual(["adopt"]);

        expect(listChoices(credential, change, grant("config.write@app", "secret.use@app", "secret.read@app")))
            .toEqual(["map"]);

        expect(listChoices(credential, change, grant("policy.manage@app"))).toEqual([]);

        expect(listChoices(credential, change, grant("policy.manage@app", "secret.declassify@app")))
            .toEqual(["except"]);
    });

    it("offers nothing while a decision waits for the agent", () => {
        const latest = {state: "waiting"} as Schema<"LoopCredentialOutcome">;

        expect(listChoices({...credential, latest}, change, {...grant(), can: () => true, holds: () => true}))
            .toEqual([]);
    });

    it("lists the places from the application upwards, as far as the permission reaches", () => {
        const {can} = grant("secret.write@app/production", "secret.write@root");

        expect(listPlaces(nodes.get("app"), "production", "adopt", can)).toEqual([
            {scopeId: "app", environmentId: "production"},
            {scopeId: "root", environmentId: "production"},
            {scopeId: "root"},
        ]);

        expect(listPlaces(nodes.get("app"), undefined, "adopt", can)).toEqual([{scopeId: "root"}]);
    });

    it("writes only what belongs to the decision, and no shared name", () => {
        const form = {name: "one", place: {scopeId: "app"}, secretId: "secret", agreed: "seen"};
        const common = {changeId: "change", digest: "a", key: credential.key};

        expect(writeItems([credential], ["change"], "a", {...form, choice: "adopt"}))
            .toEqual([{...common, decision: "adopt", name: "one", place: {scopeId: "app"}}]);

        expect(writeItems([credential], ["change"], "a", {...form, choice: "map"}))
            .toEqual([{...common, decision: "map", name: "one", secretId: "secret"}]);

        expect(writeItems([credential], ["change"], "a", {...form, choice: "rotate"}))
            .toEqual([{...common, decision: "rotate", confirmation: "seen"}]);

        const other: Credential = {...credential, key: ["token"]};
        const items = writeItems([credential, other], ["change", "peer"], "a", {...form, choice: "adopt"});

        expect(items).toHaveLength(4);
        expect(items.every(item => item.name === undefined)).toBe(true);
    });
});

describe("the dialog", () => {
    beforeEach(() => post.mockReset());

    it("rotates a shared secret only after the viewer agreed to every use", async () => {
        const shared: Credential = {
            ...credential, reason: "secret_changed", decisions: ["rotate"], hiddenUses: 1, confirmation: "uses",
        };

        const onClose = vi.fn<() => void>();

        post.mockResolvedValue({
            data: {items: [{changeId: "change", key: credential.key, accepted: true, state: "waiting"}]},
            response: new Response(),
        });

        render(
            <QueryClientProvider client={new QueryClient()}>
                <ToastProvider>
                    <CredentialDialog
                        change={change}
                        digest="a"
                        choice="rotate"
                        credentials={[shared]}
                        onClose={onClose}
                    />
                </ToastProvider>
            </QueryClientProvider>,
        );

        const submit = screen.getByRole("button", {name: "Update the secret"});

        await userEvent.type(screen.getByLabelText("Reason"), "Replaced");

        expect(submit).toBeDisabled();

        await userEvent.click(screen.getByRole("checkbox", {name: /all of these places/}));
        await userEvent.click(submit);
        await waitFor(() => expect(onClose).toHaveBeenCalled());

        expect(post.mock.calls[0]?.[1].body).toEqual({
            action: "publish",
            reason: "Replaced",
            items: [{
                changeId: "change", digest: "a", key: ["database", "password"], decision: "rotate",
                confirmation: "uses",
            }],
        });
    });
});
