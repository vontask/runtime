import {expect} from "@playwright/test";

import {capture, test} from "./session";

test("explains a live change by its keys, and publishes it", async ({ada}) => {
    await ada.goto("/tidewater/loop?state=all");
    await ada.getByRole("link", {name: "settings.yaml"}).click();

    const keys = ada.getByRole("table", {name: "Changed keys"});

    await expect(keys.getByRole("row", {name: /^title/})).toContainText("Storefront");
    await expect(keys.getByRole("row", {name: /^title/})).toContainText("Harbour");
    await expect(keys.getByRole("row", {name: /limits\.players/})).toContainText("50");
    await capture(ada, "loop-change");

    await ada.getByRole("button", {name: "Publish to configuration"}).click();
    await ada.getByRole("dialog").getByLabel("Reason").fill("The new name was agreed on");
    await ada.getByRole("dialog").getByRole("button", {name: "Publish"}).click();

    // Nothing reloads the page.
    await expect(ada.getByRole("main").getByText("Published", {exact: true}).first()).toBeVisible();
    await expect(ada.getByRole("button", {name: "Publish to configuration"})).toBeHidden();
    await capture(ada, "loop-published");

    await ada.goto("/tidewater/loop/applications");

    await expect(ada.getByRole("row", {name: /web/}).first()).toContainText("Record only");
});
