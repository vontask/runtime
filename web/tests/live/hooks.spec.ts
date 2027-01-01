import {expect} from "@playwright/test";

import {capture, test} from "./session";

test("defers change hooks in a deployment, runs them, and shows what became of each", async ({ada}) => {
    const dialog = ada.getByRole("dialog");
    const pending = ada.locator("section").filter({has: ada.getByRole("heading", {name: "Pending hooks"})});

    await ada.goto("/tidewater");
    await ada.getByRole("link", {name: "web", exact: true}).first().click();
    await ada.getByRole("navigation", {name: "Environment"}).getByRole("link", {name: "Harbour trial"}).click();
    await ada.getByRole("button", {name: "Deploy to Harbour trial"}).click();
    await dialog.getByLabel("Apply while the application runs").check();
    await dialog.getByLabel("Change hooks").selectOption("deferred");
    await capture(ada, "hooks-deploy");
    await dialog.getByRole("button", {name: "Deploy"}).click();
    await ada.waitForURL("**/deployments/**");
    await expect(ada.getByRole("status").getByText("Deployed")).toBeVisible({timeout: 60_000});

    await ada.goto("/tidewater/instances");
    await ada.getByRole("table", {name: "Instances"}).getByRole("link", {name: /^web-/}).click();

    await expect(pending.getByRole("listitem")).toHaveCount(2, {timeout: 60_000});
    await expect(pending.getByRole("listitem").filter({hasText: "Deferred"})).toHaveCount(2);
    await capture(ada, "hooks-pending");

    await pending.getByRole("button", {name: "Run hooks"}).click();

    const queued = ada.waitForResponse(response => response.url().endsWith("/commands"));

    await dialog.getByRole("button", {name: "Run hooks"}).click();

    const {id} = await (await queued).json() as {readonly id: string};

    // The hook that failed keeps waiting, and the other does not.
    await expect(pending.getByRole("listitem")).toHaveCount(1, {timeout: 60_000});
    await expect(pending.getByRole("listitem")).toContainText("notes");
    await expect(pending.getByRole("listitem")).toContainText("Failed");

    await ada.goto(`/tidewater/operations/${id}`);

    const outcomes = ada.locator("section")
        .filter({has: ada.getByRole("heading", {name: "Change hooks"})})
        .getByRole("listitem");

    await expect(outcomes.filter({hasText: "index"})).toContainText("Succeeded", {timeout: 60_000});
    await expect(outcomes.filter({hasText: "notes"})).toContainText("Failed");
    await capture(ada, "hooks-outcomes");
});
