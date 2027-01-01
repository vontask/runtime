import {expect} from "@playwright/test";

import {test} from "./session";

test("maintenance notes opens in a sandboxed frame and saves through the bridge", async ({ada}) => {
    await ada.goto("/tidewater");

    await expect(ada.locator("#runtime-theme-tokens")).toHaveCount(1);

    await expect(ada.locator("#runtime-theme-stylesheet")).toHaveAttribute(
        "href",
        /\/extensions\/[0-9a-f]{64}\/theme\.css$/,
    );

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

    await expect(notes.locator("#status")).toContainText("Signed in as");

    await notes.getByLabel("Title").fill("Bridge note");
    await notes.getByLabel("Note").fill("Saved through the message bridge.");
    await notes.getByRole("button", {name: "Add note"}).click();
    await expect(notes.locator("#status")).toHaveText("Note added.");
    await expect(notes.locator("#notes")).toContainText("Bridge note");
    await expect(notes.locator("#notes")).toContainText("Saved through the message bridge.");

    await ada.reload();
    await expect(ada.frameLocator("iframe[title='Maintenance notes']").locator("#notes")).toContainText("Bridge note");

    await ada.goto("/tidewater?safe-mode=1");

    const banner = ada.getByRole("complementary", {name: "Safe mode"});

    await expect(banner).toBeVisible();
    await expect(ada.getByRole("link", {name: "Maintenance (plugin Maintenance notes)"})).toHaveCount(0);
    await expect(ada.locator("[data-plugin-part]")).toHaveCount(0);
    await expect(ada.locator("iframe")).toHaveCount(0);
    await expect(ada.locator("#runtime-theme-tokens")).toHaveCount(0);
    await expect(ada.locator("#runtime-theme-stylesheet")).toHaveCount(0);
    await expect(ada.getByRole("heading", {level: 1})).toBeVisible();

    await banner.getByRole("link", {name: "Extension settings"}).click();
    await expect(ada.getByRole("heading", {level: 1, name: "Settings"})).toBeVisible();
    await expect(ada.getByRole("heading", {name: "Installed packages"})).toBeVisible();
    await expect(ada.getByRole("complementary", {name: "Safe mode"})).toBeVisible();
});
