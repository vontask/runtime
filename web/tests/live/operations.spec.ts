import {expect, type Locator, type Page} from "@playwright/test";

import type {Schema} from "@/api/client";

import {capture, openMenu, test} from "./session";

async function openConfiguration(page: Page): Promise<void> {
    await page.getByRole("link", {name: "web", exact: true}).first().click();
    await page.getByRole("navigation", {name: "web pages"}).getByRole("link", {name: "Configuration"}).click();
    await page.getByRole("navigation", {name: "Environment"}).getByRole("link", {name: "Harbour trial"}).click();
}

function findLayer(page: Page, name: RegExp): Locator {
    return page.getByRole("region", {name: "Layers"}).getByRole("listitem").filter({hasText: name});
}

function findInstances(page: Page): Locator {
    return page.getByRole("table", {name: "Instances"}).getByRole("row").filter({hasText: /web-/});
}

test("shows where each value comes from, and overrides one", async ({ada}) => {
    await ada.goto("/tidewater");
    await openConfiguration(ada);
    await ada.getByRole("button", {name: /settings\.yaml/}).click();

    await expect(findLayer(ada, /^storefront/)).toContainText("Provides the file");
    await expect(findLayer(ada, /^web in Harbour trial/)).toContainText("Patches values");
    await expect(ada.getByText("players: 50")).toBeVisible();

    await findLayer(ada, /^storefront/).getByRole("button", {name: /Provides the file/}).click();

    await expect(ada.getByText("players: 20")).toBeVisible();

    await ada.getByRole("button", {name: "Show the result"}).click();
    await capture(ada, "origin");

    // An override is visible in the result before anything is published, and can be dropped again.
    await ada.getByRole("button", {name: /greeting/}).click();

    await expect(findLayer(ada, /^storefront/)).toContainText("Sets the value");

    await findLayer(ada, /^web in Harbour trial/).getByRole("button", {name: "Set here"}).click();
    await ada.getByRole("textbox", {name: "Value"}).fill("only this berth");
    await ada.getByRole("button", {name: "Add to draft"}).click();

    await expect(findLayer(ada, /^web in Harbour trial/)).toContainText("Drafted");
    await expect(ada.getByRole("article").getByText("only this berth")).toBeVisible();

    await openMenu(ada, "Actions for web in Harbour trial", "Drop drafted change");

    await expect(ada.getByRole("article").getByText("only this berth")).toBeHidden();
    await expect(findLayer(ada, /^web in Harbour trial/)).not.toContainText("Sets the value");

    await findLayer(ada, /^web in Harbour trial/).getByRole("button", {name: "Set here"}).click();
    await ada.getByRole("textbox", {name: "Value"}).fill("only this berth");
    await ada.getByRole("button", {name: "Add to draft"}).click();
    await ada.getByRole("complementary", {name: "Working draft"}).getByRole("link", {name: "Review"}).click();
    await ada.getByRole("button", {name: "Publish"}).click();
    await ada.getByRole("dialog").getByLabel("What changed and why").fill("Greet one berth differently");
    await ada.getByRole("dialog").getByRole("button", {name: "Publish"}).click();
    await ada.waitForURL("**/revisions/3**");
    await ada.getByRole("button", {name: "Show greeting"}).click();

    await expect(ada.getByText("only this berth")).toBeVisible();

    await ada.goto("/tidewater/changes");

    const history = ada.getByRole("table", {name: "Published revisions"});

    await expect(history.getByRole("row")).toHaveCount(4);
    await expect(history.getByRole("row", {name: /r3 Greet one berth differently/})).toContainText("by Ada");
    await expect(history.getByRole("row", {name: /r2 Greet visitors from the dashboard/})).toBeVisible();

    await capture(ada, "history");
    await openConfiguration(ada);
    await ada.getByRole("button", {name: /greeting/}).click();

    await expect(findLayer(ada, /^web in Harbour trial/)).toContainText("Sets the value");
    await expect(findLayer(ada, /^web in Harbour trial/)).toContainText("r3");
    await expect(ada.getByRole("article").getByText("only this berth")).toBeVisible();
});

test("sets a target, and stops and starts an instance", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await ada.goto("/tidewater");
    await ada.getByRole("link", {name: "web", exact: true}).first().click();
    await ada.getByRole("navigation", {name: "Environment"}).getByRole("link", {name: "Harbour trial"}).click();
    await ada.getByRole("button", {name: "Change", exact: true}).click();
    await dialog.getByLabel("Agent labels").fill("region");

    await expect(dialog.getByRole("button", {name: "Save"})).toBeDisabled();

    await dialog.getByLabel("Agent labels").fill("region=au");
    await dialog.getByLabel("Instances").fill("2");
    await dialog.getByRole("button", {name: "Save"}).click();

    await expect(dialog).toBeHidden();
    await expect(findInstances(ada).filter({hasText: "Ready"})).toHaveCount(2, {timeout: 60_000});

    await capture(ada, "scaled");
    await ada.getByRole("button", {name: "Change", exact: true}).click();
    await dialog.getByLabel("Instances").fill("1");

    await expect(dialog.getByText("1 instance will stop and be removed.")).toBeVisible();

    await dialog.getByRole("button", {name: "Save"}).click();

    await expect(findInstances(ada)).toHaveCount(1, {timeout: 60_000});

    const [name = ""] = /web-[\w-]+/.exec(await findInstances(ada).innerText()) ?? [];

    await openMenu(ada, `Actions for ${name}`, "Stop");
    await dialog.getByRole("button", {name: "Stop"}).click();

    await expect(findInstances(ada).getByText("Stopped", {exact: true})).toBeVisible({timeout: 60_000});

    await capture(ada, "stopped");
    await openMenu(ada, `Actions for ${name}`, "Start");

    await expect(findInstances(ada).getByText("Ready", {exact: true})).toBeVisible({timeout: 60_000});
});

test("limits an application, gives it a volume, and shows both on its instance", async ({ada}) => {
    const dialog = ada.getByRole("dialog");
    const limits = ada.getByRole("region", {name: "Limits"});
    const volume = ada.getByRole("group", {name: "Volume 1"});

    await ada.goto("/tidewater");
    await openConfiguration(ada);
    await ada.getByRole("button", {name: /How it runs/}).click();
    await findLayer(ada, /^web(?! in)/).getByRole("button", {name: "Edit"}).click();

    await limits.getByLabel("Memory", {exact: true}).fill("64");
    await expect(limits.getByText("Enter a number followed by a unit")).toBeVisible();
    await expect(ada.getByRole("button", {name: "Add to draft"})).toBeDisabled();

    await limits.getByLabel("Memory", {exact: true}).fill("64 MiB");
    await ada.getByRole("button", {name: "Add volume"}).click();
    await volume.getByLabel("Name").fill("cargo");
    await volume.getByLabel("Path").fill("/cargo");
    await volume.getByLabel("Size limit").fill("16 MiB");
    await capture(ada, "edit-workload");
    await ada.getByRole("button", {name: "Add to draft"}).click();

    await expect(ada.getByText("64 MiB memory")).toContainText("from web");

    await ada.getByRole("complementary", {name: "Working draft"}).getByRole("link", {name: "Review"}).click();
    await ada.getByRole("button", {name: "Publish"}).click();
    await dialog.getByLabel("What changed and why").fill("Limit the shop and keep its cargo");
    await dialog.getByRole("button", {name: "Publish"}).click();
    await ada.waitForURL("**/revisions/4**");

    await ada.getByRole("link", {name: "web", exact: true}).first().click();
    await ada.getByRole("button", {name: "Deploy to Harbour trial"}).click();
    await dialog.getByRole("button", {name: "Deploy"}).click();
    await ada.waitForURL("**/deployments/**");
    await expect(ada.getByRole("status").getByText("Deployed")).toBeVisible({timeout: 60_000});

    await ada.goto("/tidewater/instances");
    await findInstances(ada).getByRole("link", {name: /^web-/}).click();

    await expect(ada.getByText("of 64 MiB")).toBeVisible();

    await expect(ada.getByRole("table", {name: "Volumes"}).getByRole("row", {name: /cargo/}))
        .toContainText("/cargo16 MiB");

    await expect(ada.getByText("No crash has been recorded.")).toBeVisible();
    await capture(ada, "instance");
});

test("deletes what a removed instance left behind", async ({ada}) => {
    const dialog = ada.getByRole("dialog");
    const rows = ada.getByRole("table", {name: "Data kept after removal"}).getByRole("row").filter({hasText: /web-/});

    await ada.goto("/tidewater/instances");
    await ada.getByRole("link", {name: "Data kept after removal"}).click();
    await expect(rows).toHaveCount(1);

    const [name = ""] = /web-[\w-]+/.exec(await rows.innerText()) ?? [];

    await ada.getByRole("button", {name: `Delete the data of ${name}`}).click();
    await expect(dialog.getByText("The files of the instance")).toBeVisible();
    await expect(dialog.getByRole("button", {name: "Delete data"})).toBeDisabled();
    await dialog.getByLabel("Name of the instance").fill(name);
    await capture(ada, "delete-data");
    await dialog.getByRole("button", {name: "Delete data"}).click();

    await expect(ada.getByText("No data is kept")).toBeVisible({timeout: 60_000});
});

test("keeps the credentials of an image registry to itself", async ({ada}) => {
    const dialog = ada.getByRole("dialog");
    const host = "registry.example.com:5000";

    await ada.goto("/tidewater/settings/registries");
    await ada.getByRole("button", {name: "Add registry"}).click();
    await dialog.getByLabel("Host").fill(host);
    await dialog.getByLabel("User name").fill("harbour");
    await dialog.getByLabel("Password or access token").fill("not-a-real-password");
    await dialog.getByRole("button", {name: "Add registry"}).click();

    await expect(ada.getByRole("row", {name: new RegExp(host)})).toContainText("harbour");

    await openMenu(ada, `Actions for ${host}`, "Replace credentials");
    await expect(dialog.getByLabel("Password or access token")).toHaveValue("");
    await ada.keyboard.press("Escape");

    await openMenu(ada, `Actions for ${host}`, "Delete");
    await dialog.getByRole("button", {name: "Delete registry"}).click();
    await expect(ada.getByText("No image registries")).toBeVisible();
});

test("revokes an agent", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await ada.goto("/tidewater/agents");
    await ada.getByRole("link", {name: "harbour-1"}).click();
    await openMenu(ada, "Agent actions", "Revoke");

    await expect(dialog).toContainText("Its credential stops working.");

    await dialog.getByRole("button", {name: "Revoke"}).click();
    await ada.waitForURL(/\/agents(\?|$)/);

    await expect(ada.getByText("harbour-1 revoked", {exact: true})).toBeVisible();
    await expect(ada.getByRole("link", {name: "harbour-1"})).toBeHidden();

    await capture(ada, "revoked");

    const {workspaces} = await (await ada.request.get("/api/v1/me")).json() as Schema<"Principal">;
    const listed = await ada.request.get(`/api/v1/workspaces/${workspaces[0]?.workspaceId}/agents?revoked=true`);
    const {items} = await listed.json() as {readonly items: readonly Schema<"Agent">[]};

    expect(items.map(agent => agent.state)).toEqual(["revoked"]);
});
