import {expect} from "@playwright/test";

import {test} from "./session";

test("maintenance notes opens in a sandboxed frame and saves through the bridge", async ({ada}) => {
    await ada.goto("/tidewater");

    const entry = ada.getByRole("link", {name: "Maintenance (plugin Maintenance notes)"});

    await expect(entry).toBeVisible();
    await entry.click();
    await expect(ada).toHaveURL(/\/tidewater\/plugin-pages\/[^/]+\/notes-page$/);

    const part = ada.locator("[data-plugin-part='examples/maintenance-notes']");
    const frame = part.locator("iframe");

    await expect(frame).toHaveAttribute("sandbox", "allow-scripts");
    await expect(frame).toHaveAttribute("title", "Maintenance notes");

    const notes = ada.frameLocator("iframe[title='Maintenance notes']");

    await expect(notes.locator("h1")).toHaveText("Maintenance notes");
    await notes.getByLabel("Title").fill("Bridge note");
    await notes.getByLabel("Note").fill("Saved through the message bridge.");
    await notes.getByRole("button", {name: "Add note"}).click();
    await expect(notes.locator("#status")).toHaveText("Note added.");
    await expect(notes.locator("#notes")).toContainText("Bridge note");
    await expect(notes.locator("#notes")).toContainText("Saved through the message bridge.");

    await ada.reload();
    await expect(ada.frameLocator("iframe[title='Maintenance notes']").locator("#notes")).toContainText("Bridge note");
});
