import {createServer, type Server} from "node:http";
import type {AddressInfo} from "node:net";

import {expect, type Page} from "@playwright/test";

import {capture, openMenu, readSetting, refusals, test} from "./session";

/** Submits a refused change, has the second person approve it, and applies it. */
async function carry(ada: Page, ben: Page, reason: string): Promise<void> {
    const dialog = ada.getByRole("dialog", {name: "This needs approval"});

    await dialog.getByLabel("Reason").fill(reason);
    await dialog.getByRole("button", {name: "Submit for approval"}).click();
    await ada.waitForURL("**/proposals/**");

    await expect(ada.getByRole("button", {name: "Apply"})).toBeHidden();

    await ben.goto(ada.url());
    await ben.getByRole("button", {name: "Approve", exact: true}).click();
    await ben.getByRole("dialog").getByRole("button", {name: "Approve"}).click();

    await expect(ben.getByRole("dialog")).toBeHidden();

    await ada.getByRole("button", {name: "Apply"}).click();
    await ada.getByRole("dialog", {name: "Apply this change?"}).getByRole("button", {name: "Apply"}).click();

    await expect(ada.getByRole("status").getByText("Applied", {exact: true}).first()).toBeVisible();
}

/** Answers discovery, which is all Runtime asks of a provider before somebody signs in through it. */
async function listen(): Promise<{readonly issuer: string; readonly server: Server}> {
    let issuer = "";

    const server: Server = createServer((_request, response) => {
        response.setHeader("content-type", "application/json");

        response.end(JSON.stringify({
            issuer,
            authorization_endpoint: `${issuer}/authorise`,
            token_endpoint: `${issuer}/token`,
            jwks_uri: `${issuer}/keys`,
            id_token_signing_alg_values_supported: ["RS256"],
        }));
    });

    await new Promise<void>(resolve => server.listen(0, "127.0.0.1", resolve));

    issuer = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;

    return {issuer, server};
}

test("proposes a grant and a policy deletion once administration needs approval", async ({ada, ben}) => {
    const dialog = ada.getByRole("dialog");
    const policies = ada.getByRole("table", {name: "Policies"});

    refusals.add(ada);

    await ada.goto("/tidewater/settings/policies");
    await ada.getByRole("button", {name: "Add policy"}).click();
    await ada.getByRole("menuitem", {name: /^Approval/}).click();
    await dialog.getByLabel("Policy type").selectOption("Administration");
    await dialog.getByRole("button", {name: "Add policy"}).click();

    await expect(policies.getByRole("row", {name: /Administration/})).toContainText("1 approval");

    await ada.goto("/tidewater/settings/members");

    const member = ada.getByRole("row").filter({hasText: readSetting("LIVE_REVIEWER_EMAIL")});

    await openMenu(ada, "Actions for Ben", "Give access");
    await dialog.getByLabel("Role").selectOption("Auditor");
    await dialog.getByRole("button", {name: "Give access"}).click();
    await capture(ada, "grant-needs-approval");
    await carry(ada, ben, "Ben reads the records");
    await capture(ada, "grant-applied");
    await ada.goto("/tidewater/settings/members");

    await expect(member).toContainText("Auditor");

    // Sending records somewhere new needs approval too, so the destination waits switched off for its proposal.
    await ada.goto("/tidewater/activity/delivery");
    await ada.getByRole("button", {name: "Add destination"}).click();
    await dialog.getByLabel("Name").fill("Harbour archive");
    await dialog.getByLabel("Endpoint").fill("https://archive.invalid/records");
    await dialog.getByRole("button", {name: "Add destination"}).click();
    await dialog.getByRole("button", {name: "Add switched off"}).click();
    await carry(ada, ben, "The records need a second home");
    await ada.goto("/tidewater/activity/delivery");

    await expect(ada.getByRole("button", {name: "Switch off Harbour archive"})).toBeVisible();

    // The policy covers its own removal.
    await ada.goto("/tidewater/settings/policies");
    await openMenu(ada, "Actions for the administration policy", "Delete");
    await dialog.getByRole("button", {name: "Delete"}).click();
    await carry(ada, ben, "Administration no longer needs a second person");
    await ada.goto("/tidewater/settings/policies");

    await expect(policies.getByRole("row", {name: /Publishing/})).toBeVisible();
    await expect(policies.getByRole("row", {name: /Administration/})).toBeHidden();
});

test("manages identity providers, mapped groups, resets, delivery, and keys", async ({ada}) => {
    const dialog = ada.getByRole("dialog");
    const {issuer, server} = await listen();

    refusals.add(ada);

    try {
        await ada.goto("/tidewater/settings/providers");
        await ada.getByRole("button", {name: "Add provider"}).click();
        await dialog.getByLabel("Name").fill("Harbour directory");
        await dialog.getByLabel("Issuer").fill(issuer);
        await dialog.getByLabel("Client ID").fill("runtime");
        await dialog.getByLabel("Client secret (optional)").fill("live-client-secret");
        await dialog.getByRole("button", {name: "Add provider"}).click();

        await expect(dialog).toContainText("/api/v1/sign-ins/callback");

        await dialog.getByRole("button", {name: "Done"}).click();
        await openMenu(ada, "Actions for Harbour directory", "Edit");

        await expect(dialog.getByLabel("New client secret (optional)")).toHaveValue("");

        await dialog.getByRole("button", {name: "Cancel"}).click();
        await ada.goto("/tidewater/settings/members");
        await ada.getByRole("button", {name: "Map a group"}).click();
        await dialog.getByLabel("Group", {exact: true}).fill("harbour-crew");
        await dialog.getByRole("button", {name: "Map group"}).click();

        await expect(ada.getByRole("table", {name: "Group mappings"})).toContainText("harbour-crew");

        await capture(ada, "group-mapped");
        await ada.goto("/tidewater/settings/providers");
        await openMenu(ada, "Actions for Harbour directory", "Delete");
        await dialog.getByRole("button", {name: "Delete provider"}).click();

        await expect(dialog.getByRole("alert")).toBeVisible();

        await ada.goto("/tidewater/settings/members");
        await openMenu(ada, "Actions for harbour-crew", "Delete mapping");
        await dialog.getByRole("button", {name: "Delete mapping"}).click();

        await expect(ada.getByText("No mapped groups")).toBeVisible();

        await ada.goto("/tidewater/settings/providers");
        await openMenu(ada, "Actions for Harbour directory", "Delete");
        await dialog.getByRole("button", {name: "Delete provider"}).click();

        await expect(ada.getByText("Harbour directory deleted", {exact: true})).toBeVisible();
        await expect(ada.getByText("No identity providers")).toBeVisible();
    } finally {
        server.close();
    }

    await ada.goto("/tidewater/settings/users");
    await openMenu(ada, "Actions for Ben", "Issue a reset code");
    await dialog.getByRole("button", {name: "Issue reset code"}).click();

    await expect(dialog.getByText(/^vtx_/)).toBeVisible();

    await dialog.getByRole("button", {name: "Done"}).click();
    await ada.goto("/tidewater/activity/delivery");
    await ada.getByRole("button", {name: "Switch off Harbour archive"}).click();
    await dialog.getByRole("button", {name: "Switch off"}).click();

    await expect(ada.getByRole("button", {name: "Switch on Harbour archive"})).toBeVisible();

    await capture(ada, "delivery");
    await ada.getByRole("button", {name: "Delete Harbour archive"}).click();
    await dialog.getByRole("button", {name: "Delete"}).click();

    await expect(ada.getByText("Harbour archive deleted", {exact: true})).toBeVisible();

    await ada.goto("/tidewater/settings/keys");

    await expect(ada.getByRole("table", {name: "Master keys"}).getByRole("row", {name: /Active/}))
        .toContainText("1 of 1");
});
