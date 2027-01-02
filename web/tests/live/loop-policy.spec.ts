import {expect} from "@playwright/test";

import {capture, test} from "./session";

test("records live changes, and collects files outside the configuration", async ({ada}) => {
    await ada.goto("/tidewater/loop");

    await expect(ada.getByText("Edits on running instances are not watched yet")).toBeVisible();

    await ada.getByRole("main").getByRole("link", {name: "Add live change policy"}).click();
    await ada.getByLabel("Application or group", {exact: true}).selectOption({label: "storefront / web"});
    await ada.getByLabel("Environment", {exact: true}).selectOption({label: "Harbour trial"});
    await ada.getByRole("button", {name: "Add rule"}).click();

    // The page names what is wrong before anything is sent.
    await ada.getByLabel("Pattern").fill("/data");
    await ada.getByRole("button", {name: "Add policy"}).click();

    await expect(ada.getByRole("alert")).toContainText("Correct the marked settings");

    await ada.getByLabel("Pattern").fill("notes/**");
    await ada.getByRole("button", {name: "Add policy"}).click();

    await expect(ada.getByRole("heading", {name: "web", level: 1})).toBeVisible();

    await capture(ada, "loop-policy");
    await ada.goto("/tidewater/loop");

    await expect(ada.getByText("No edit is waiting for a decision.")).toBeVisible();
});
