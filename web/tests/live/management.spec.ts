import {expect} from "@playwright/test";

import type {Schema} from "@/api/client";

import {capture, openMenu, readSetting, signIn, test} from "./session";

test("creates, renames, archives, and restores an environment", async ({ada}) => {
    await ada.goto("/tidewater/settings/environments");

    const dialog = ada.getByRole("dialog");

    await ada.getByRole("button", {name: "New environment"}).click();
    await dialog.getByLabel("Name").fill("Spare berth");

    await expect(dialog.getByLabel("Slug")).toHaveValue("spare-berth");

    await dialog.getByRole("button", {name: "Create environment"}).click();

    await openMenu(ada, "Actions for Spare berth", "Rename");
    await dialog.getByLabel("Name").fill("Dry dock");
    await dialog.getByRole("button", {name: "Rename"}).click();

    // The tab shows that the rest of the dashboard follows, and the slug stays because links use it.
    const tabs = ada.getByRole("navigation", {name: "Environment"});

    await expect(ada.getByRole("row", {name: /Dry dock/})).toContainText("spare-berth");

    await openMenu(ada, "Actions for Dry dock", "Archive");
    await dialog.getByRole("button", {name: "Archive"}).click();

    const archived = ada.getByRole("table", {name: "Archived environments"}).getByRole("row", {name: /Dry dock/});

    await expect(archived).toBeVisible();

    await capture(ada, "environments");
    await openMenu(ada, "Actions for Dry dock", "Restore");

    await expect(ada.getByRole("table", {name: "Environments", exact: true})).toContainText("Dry dock");
    await expect(archived).toBeHidden();

    await ada.goto("/tidewater");

    await expect(tabs.getByRole("link", {name: "Dry dock"})).toBeVisible();
});

test("creates, renames, and moves a group and an application", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await ada.goto("/tidewater/applications");
    await openMenu(ada, "Add to the workspace", "New group");
    await dialog.getByLabel("Name").fill("Kiosks");
    await dialog.getByRole("button", {name: "Create group"}).click();

    await expect(ada.getByRole("heading", {name: "Kiosks", level: 1})).toBeVisible();

    await ada.getByRole("button", {name: "New application"}).first().click();
    await dialog.getByLabel("Name").fill("Signs");
    await dialog.getByRole("button", {name: "Create application"}).click();

    await expect(ada.getByRole("heading", {name: "Signs", level: 1})).toBeVisible();

    const row = ada.getByRole("treeitem", {name: "Signs"});

    await row.hover();
    await openMenu(ada, "Actions for Signs", "Rename");
    await dialog.getByLabel("Name").fill("Signage");
    await dialog.getByLabel("Slug").fill("signage");
    await dialog.getByRole("button", {name: "Save"}).click();

    await expect(ada.getByRole("heading", {name: "Signage", level: 1})).toBeVisible();

    await openMenu(ada, "More for Signage", /^Move/);
    await dialog.getByLabel("Move to").click();
    await ada.getByRole("option", {name: /^storefront/}).click();

    await expect(dialog.getByText("Settings change.")).toBeVisible();
    await expect(dialog.getByRole("heading", {name: "Affected applications"})).toBeVisible();
    await expect(dialog.getByText("Working out the impact")).toBeHidden();
    await expect(dialog.getByRole("alert")).toBeHidden();

    await capture(ada, "move-scope");
    await dialog.getByRole("button", {name: "Move", exact: true}).click();

    await expect(ada.getByRole("heading", {name: "Signage", level: 1})).toBeVisible();

    await expect(ada.getByRole("navigation", {name: "Breadcrumbs"}).getByRole("link", {name: "storefront"}))
        .toBeVisible();
});

test("adds members, and grants and withdraws their access", async ({ada, page}) => {
    await ada.goto("/tidewater/settings/members");

    const dialog = ada.getByRole("dialog");

    async function addMember(name: string, email: string, password: string): Promise<void> {
        await ada.getByRole("button", {name: "Add member"}).click();
        await dialog.getByLabel("Email address").fill(email);
        await dialog.getByLabel("Create an account for them").check();
        await dialog.getByLabel("Name", {exact: true}).fill(name);
        await dialog.getByLabel("Initial password").fill(password);
        await dialog.getByRole("button", {name: "Add member"}).click();

        await expect(dialog.getByText(`Give access to ${name}`)).toBeVisible();
    }

    await addMember("Ben", readSetting("LIVE_REVIEWER_EMAIL"), readSetting("LIVE_REVIEWER_PASSWORD"));
    await dialog.getByLabel("Role").selectOption("Operator");

    await capture(ada, "grant-access");
    await dialog.getByRole("button", {name: "Give access"}).click();

    const ben = ada.getByRole("row").filter({hasText: readSetting("LIVE_REVIEWER_EMAIL")});

    await expect(ben).toContainText("Operator");

    await openMenu(ada, "Actions for Ben", "Give access");
    await dialog.getByLabel("Role").selectOption("Auditor");
    await dialog.getByLabel("Application or group").selectOption("storefront");
    await dialog.getByLabel("Environment").selectOption("Harbour trial");
    await dialog.getByRole("button", {name: "Give access"}).click();

    await expect(ben).toContainText("Auditoron storefront, Harbour trial only");

    await openMenu(ada, "Actions for Ben", /^Remove Auditor/);
    await dialog.getByRole("button", {name: "Remove access"}).click();

    await expect(ben).not.toContainText("Auditor");

    await addMember("Cat", "cat@example.com", readSetting("LIVE_REVIEWER_PASSWORD"));
    await dialog.getByRole("button", {name: "Cancel"}).click();

    const cat = ada.getByRole("row").filter({hasText: "cat@example.com"});

    await expect(cat).toContainText("No access yet");

    await capture(ada, "members");
    await openMenu(ada, "Actions for Cat", "Remove from workspace");
    await dialog.getByRole("button", {name: "Remove"}).click();

    await expect(dialog).toBeHidden();
    await expect(cat).toBeHidden();

    await signIn(page, readSetting("LIVE_REVIEWER_EMAIL"), readSetting("LIVE_REVIEWER_PASSWORD"));
    await page.goto("/tidewater/settings");

    const panels = page.getByRole("navigation", {name: "Settings"});

    await expect(panels.getByRole("link", {name: "Environments"})).toBeVisible();
    await expect(panels.getByRole("link", {name: "Members"})).toBeHidden();
});

test("issues a token that works only with its grant and until it is revoked", async ({ada, request}) => {
    await ada.goto("/tidewater/settings/tokens");

    const dialog = ada.getByRole("dialog");

    await ada.getByRole("button", {name: "New token"}).click();
    await dialog.getByLabel("Name").fill("Release pipeline");
    await dialog.getByLabel("Expires after").selectOption("30 days");
    await dialog.getByRole("button", {name: "Create token"}).click();

    const headers = {Authorization: `Bearer ${await dialog.locator("code").innerText()}`};
    const {workspaces} = await (await ada.request.get("/api/v1/me")).json() as Schema<"Principal">;
    const scopes = `/api/v1/workspaces/${workspaces[0]?.workspaceId}/scopes`;

    expect((await request.get(scopes, {headers})).status()).not.toBe(200);

    await dialog.getByRole("button", {name: "Give access"}).click();
    await dialog.getByLabel("Role").selectOption("Viewer");
    await dialog.getByRole("button", {name: "Give access"}).click();

    const token = ada.getByRole("main").getByRole("row").filter({hasText: "Release pipeline"});

    await expect(token).toContainText("Acts for Ada");
    await expect(token.getByText("Viewer")).toBeVisible();

    expect((await request.get(scopes, {headers})).status()).toBe(200);

    await capture(ada, "tokens");
    await openMenu(ada, "Actions for Release pipeline", "Revoke");
    await dialog.getByRole("button", {name: "Revoke"}).click();

    // An open dialog hides the page behind it, so the row is not yet gone while one is shown.
    await expect(dialog).toBeHidden();
    await expect(token).toBeHidden();

    expect((await request.get(scopes, {headers})).status()).toBe(401);
});

test("restarts an instance, and renames, pauses, and adds machines", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await ada.goto("/tidewater/instances");
    await ada.getByRole("button", {name: /^Actions for web-/}).click();
    await ada.getByRole("menuitem", {name: "Restart"}).click();
    await dialog.getByRole("button", {name: "Restart"}).click();

    await expect(ada.getByText(/^Restart queued for /).first()).toBeVisible();

    await ada.goto("/tidewater/agents");
    await ada.getByRole("link", {name: "harbour-1"}).click();
    await openMenu(ada, "Machine actions", "Rename");
    await dialog.getByLabel("Name").fill("harbour-one");
    await dialog.getByRole("button", {name: "Rename"}).click();

    await expect(ada.getByRole("heading", {name: "harbour-one"})).toBeVisible();

    await openMenu(ada, "Machine actions", "Pause new instances");

    // The filter of the list offers the same words, so they count only in the details and in the row.
    const details = ada.getByRole("region", {name: "Machine details"});
    const machine = ada.getByRole("table", {name: "Machines"}).getByRole("row", {name: /harbour-one/});

    await expect(details.getByText("No new instances").first()).toBeVisible();
    await expect(machine).toContainText("No new instances");

    await openMenu(ada, "Machine actions", "Resume new instances");

    await expect(details.getByText("No new instances")).toHaveCount(0);
    await expect(machine).not.toContainText("No new instances");

    await ada.goto("/tidewater/agents");
    await ada.getByRole("button", {name: "Add a machine"}).click();
    await dialog.getByLabel("Machine name").fill("harbour-2");
    await dialog.getByRole("button", {name: "Create setup token"}).click();

    await expect(dialog.getByText("RUNTIME_ENROLMENT_TOKEN")).toBeVisible();

    await dialog.getByRole("button", {name: "Done"}).click();

    const enrolment = ada.getByRole("table", {name: "Unused setup tokens"}).getByRole("row", {name: /harbour-2/});

    await openMenu(ada, "Actions for harbour-2", "Withdraw");
    await dialog.getByRole("button", {name: "Withdraw"}).click();

    await expect(enrolment).toBeHidden();
});

test("asks for approval only once policies exist", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await ada.goto("/tidewater/settings/policies");

    await expect(ada.getByText("Nothing needs approval")).toBeVisible();

    await capture(ada, "no-policies");
    await ada.getByRole("button", {name: "Add policy"}).click();
    await ada.getByRole("menuitem", {name: /^Approval/}).click();
    await dialog.getByRole("button", {name: "Add policy"}).click();

    const table = ada.getByRole("table", {name: "Policies"});

    await expect(table.getByRole("row", {name: /Publishing/})).toContainText("1 approval from anyone");

    await ada.getByRole("button", {name: "Add policy"}).click();
    await ada.getByRole("menuitem", {name: /^Approval/}).click();
    await dialog.getByLabel("Policy type").selectOption("Deploying");
    await dialog.getByLabel("Environment").selectOption("Harbour trial");

    await capture(ada, "add-policy");
    await dialog.getByRole("button", {name: "Add policy"}).click();

    await expect(table.getByRole("row", {name: /Deploying/})).toContainText("Harbour trial");

    await capture(ada, "policies");
});
