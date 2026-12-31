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
