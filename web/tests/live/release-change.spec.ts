import {expect} from "@playwright/test";

import {capture, chooseEnvironment, openScope, openView, readSetting, test} from "./session";

test("changes, publishes, and deploys a running application", async ({page}) => {
    await page.goto("/");

    await page.getByLabel("Email address").fill(readSetting("LIVE_EMAIL"));
    await page.getByLabel("Password").fill("not-the-password");
    await page.getByRole("button", {name: "Sign in"}).click();

    await expect(page.getByRole("alert")).toBeVisible();

    await page.getByLabel("Password").fill(readSetting("LIVE_PASSWORD"));
    await page.getByRole("button", {name: "Sign in"}).click();
    await page.waitForURL("**/tidewater**");

    await openScope(page, "web");
    await chooseEnvironment(page, "Harbour trial");

    await expect(page.getByText("1 of 1 ready")).toBeVisible();

    await capture(page, "application");

    await openView(page, "storefront", "Configuration");
    await page.getByRole("searchbox", {name: "Find a file"}).fill("greeting");
    await page.getByRole("treeitem", {name: /greeting/}).click();
    await page.getByRole("region", {name: "Layers"}).getByRole("button", {name: "Edit", exact: true}).click();
    await page.getByRole("textbox", {name: "Value"}).fill("changed in the browser");

    await capture(page, "edit-variable");

    await page.getByRole("button", {name: "Save to draft"}).click();
    await page.getByRole("complementary", {name: "Working draft"}).getByRole("link", {name: "Review"}).click();
    await page.getByRole("button", {name: "Publish"}).click();

    const dialog = page.getByRole("dialog");

    await dialog.getByLabel("What changed and why").fill("Greet visitors from the dashboard");

    await capture(page, "publish");

    await dialog.getByRole("button", {name: "Publish"}).click();
    await page.waitForURL("**/revisions/2**");

    await capture(page, "revision");

    await openScope(page, "web");
    await chooseEnvironment(page, "Harbour trial");
    await page.getByRole("button", {name: "Deploy to Harbour trial"}).click();

    await expect(dialog.getByRole("button", {name: "Deploy"})).toBeEnabled();

    await capture(page, "deploy");

    await dialog.getByRole("button", {name: "Deploy"}).click();
    await page.waitForURL("**/deployments/**");

    // Nothing reloads the page, so this also proves that events reach it.
    await expect(page.getByRole("status").getByText("Deployed")).toBeVisible({timeout: 60_000});

    await capture(page, "deployment");
});
