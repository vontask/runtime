import {render, screen, waitFor} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type {ReactElement} from "react";
import {beforeEach, describe, expect, it, vi} from "vitest";

import {ApiError} from "@/api/client";
import {CredentialProvider, useCredentialGate, type Decided} from "@/features/secrets/credential-gate";
import {locateFinding, suggestChoices, writeDecisions, type Finding} from "@/features/secrets/credential-findings";
import {ToastProvider} from "@/ui/toast";

const granted = vi.hoisted(() => new Set<string>());

vi.mock("@/app/workspace", () => ({
    useWorkspace: () => ({can: (permission: string) => granted.has(permission)}),
}));

function find(id: string, rest: Partial<Finding> = {}): Finding {
    return {
        id, kind: "name", confidence: "likely", path: "config.yaml", key: ["database", id], line: 4,
        extractable: true, whole: false, ...rest,
    };
}

function detect(...findings: readonly Finding[]): ApiError {
    return new ApiError("credentials_detected", "Decide.", 422, {findings});
}

const outcome = vi.fn<(result: unknown) => void>();

function Sender({send}: {readonly send: (decided: Decided) => Promise<string>}): ReactElement {
    const gate = useCredentialGate();

    return (
        <button type="button" onClick={() => void gate({scopeId: "a"}, send).then(outcome, outcome)}>Send</button>
    );
}

async function start(send: (decided: Decided) => Promise<string>): Promise<void> {
    render(<ToastProvider><CredentialProvider><Sender send={send} /></CredentialProvider></ToastProvider>);

    await userEvent.click(screen.getByRole("button", {name: "Send"}));
}

beforeEach(() => {
    outcome.mockReset();
    granted.clear();
    granted.add("secret.write").add("secret.declassify");
});

describe("findings", () => {
    it("suggests a secret only where one is possible and permitted", () => {
        const findings = [find("one"), find("two", {extractable: false})];

        expect(suggestChoices(findings, true)).toEqual({one: "extract", two: ""});
        expect(suggestChoices(findings, false)).toEqual({one: "", two: ""});
        expect(writeDecisions({one: "extract", two: ""})).toEqual({findings: [{id: "one", action: "extract"}]});
    });

    it("names a place by its keys and line", () => {
        expect(locateFinding(find("password"))).toBe("database › password, line 4");

        const whole: Finding = {
            id: "a", kind: "file", confidence: "likely", path: ".env", extractable: true, whole: true,
        };

        expect(locateFinding(whole)).toBe("");
    });
});

describe("the gate", () => {
    it("stays out of the way of content without credentials", async () => {
        await start(() => Promise.resolve("saved"));
        await waitFor(() => expect(outcome).toHaveBeenCalledWith("saved"));

        expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("keeps earlier decisions when the server asks about further findings", async () => {
        const send = vi.fn<(decided: Decided) => Promise<string>>()
            .mockRejectedValueOnce(detect(find("one")))
            .mockRejectedValueOnce(detect(find("two", {extractable: false})))
            .mockResolvedValueOnce("saved");

        await start(send);
        await userEvent.click(await screen.findByRole("button", {name: "Save"}));
        await screen.findByText("database › two, line 4");

        expect(screen.getByRole("button", {name: "Save"})).toBeDisabled();

        await userEvent.click(screen.getByText("Keep readable"));
        await userEvent.click(screen.getByRole("button", {name: "Save"}));
        await waitFor(() => expect(outcome).toHaveBeenCalledWith("saved"));

        expect(send.mock.calls.map(([decided]) => decided)).toEqual([
            {},
            {credentials: {findings: [{id: "one", action: "extract"}]}},
            {credentials: {findings: [{id: "one", action: "extract"}, {id: "two", action: "allow"}]}},
        ]);

        expect(await screen.findByText("1 credential stored as a secret")).toBeInTheDocument();
    });

    it("sends nothing more when the reader cancels", async () => {
        const send = vi.fn(() => Promise.reject(detect(find("one"))));

        await start(send);
        await userEvent.click(await screen.findByRole("button", {name: "Cancel"}));
        await waitFor(() => expect(outcome).toHaveBeenCalled());

        expect(outcome).toHaveBeenCalledWith(expect.objectContaining({code: "credentials_undecided"}));

        expect(send).toHaveBeenCalledOnce();
    });

    it("offers only what the reader may do", async () => {
        granted.clear();

        await start(() => Promise.reject(detect(find("one"))));

        expect(await screen.findByText(/not allowed to create secrets here/)).toBeInTheDocument();
        expect(screen.queryByText("Store as a secret")).toBeNull();
        expect(screen.queryByText("Keep readable")).toBeNull();
        expect(screen.getByRole("button", {name: "Save"})).toBeDisabled();
    });

    it("passes other failures on", async () => {
        const failure = new ApiError("forbidden", "No.", 403);

        await start(() => Promise.reject(failure));
        await waitFor(() => expect(outcome).toHaveBeenCalledWith(failure));
    });
});
