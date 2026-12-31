import {expect} from "@playwright/test";

import {capture, readSetting, test} from "./session";

test("sets up a new installation and its first workspace", async ({page}) => {
    await page.goto("/");

    await page.getByLabel("Setup token").fill(readSetting("LIVE_SETUP_TOKEN"));
    await page.getByLabel("Your name").fill("Ada");
    await page.getByLabel("Email address").fill(readSetting("LIVE_EMAIL"));
    await page.getByLabel("Password").fill(readSetting("LIVE_PASSWORD"));
    await page.getByRole("button", {name: "Create administrator"}).click();

    await page.getByRole("button", {name: "New workspace"}).click();
    await page.getByLabel("Name").fill("Tidewater");

    await expect(page.getByLabel("Slug")).toHaveValue("tidewater");

    await capture(page, "create-workspace");
    await page.getByRole("button", {name: "Create workspace"}).click();
    await page.waitForURL("**/tidewater");

    await expect(page.getByRole("heading", {name: "Set up this workspace"})).toBeVisible();

    await capture(page, "empty-workspace");
});
