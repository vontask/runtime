import {expect, type Page} from "@playwright/test";

import {capture, refusals, test} from "./session";

async function openInstance(page: Page, view: "Console" | "Files"): Promise<void> {
    await page.goto("/tidewater/instances");
    await page.getByRole("table", {name: "Instances"}).getByRole("link", {name: /^web-/}).first().click();
    await page.getByRole("navigation", {name: "Instance", exact: true}).getByRole("link", {name: view}).click();
}

async function writeText(page: Page, text: string): Promise<void> {
    await page.locator(".cm-content").click();
    await page.keyboard.press("Control+End");
    await page.keyboard.type(text);
}

test("sends a command, sees what it does, and finds it again", async ({ada}) => {
    await openInstance(ada, "Console");

    const log = ada.getByRole("log");

    await expect(ada.getByRole("status").filter({hasText: "Live"})).toBeVisible();

    await ada.getByLabel("Command").fill("lower the gangway");
    await ada.keyboard.press("Enter");

    await expect(log.getByText("heard lower the gangway", {exact: true})).toBeVisible();
    await capture(ada, "console");

    await ada.getByLabel("Command").press("ArrowUp");
    await expect(ada.getByLabel("Command")).toHaveValue("lower the gangway");

    await ada.reload();
    await expect(log.getByText("heard lower the gangway", {exact: true})).toBeVisible();

    await ada.getByLabel("Search the output").fill("GANGWAY");
    await ada.keyboard.press("Enter");
    await expect(ada.getByText(/^1 line with/)).toBeVisible();

    await ada.getByRole("button", {name: /Show the output around/}).click();
    await expect(log.getByText("heard lower the gangway", {exact: true})).toBeVisible();
});

test("creates and edits a file, and keeps both texts when somebody else was faster", async ({ada}) => {
    await openInstance(ada, "Files");

    await ada.getByRole("button", {name: "New file"}).click();
    await ada.getByRole("dialog").getByLabel("Name").fill("notes.txt");
    await ada.getByRole("dialog").getByRole("button", {name: "Create"}).click();

    await writeText(ada, "Berth 4 is free.");
    await ada.getByRole("button", {name: "Save"}).click();
    await expect(ada.getByText("Unsaved changes")).toBeHidden();

    const other = await ada.context().newPage();

    await other.goto(ada.url());
    await expect(other.locator(".cm-content")).toContainText("Berth 4 is free.");
    await writeText(other, " Berth 5 too.");
    await other.getByRole("button", {name: "Save"}).click();
    await expect(other.getByText("Unsaved changes")).toBeHidden();
    await other.close();

    refusals.add(ada);

    await writeText(ada, " Ask the pilot.");
    await ada.getByRole("button", {name: "Save"}).click();
    await expect(ada.getByText("This file changed while you were editing it")).toBeVisible();
    await expect(ada.locator(".cm-content")).toContainText("Berth 4 is free. Ask the pilot.");
    await expect(ada.locator(".cm-content")).toContainText("Berth 5 too.");
    await capture(ada, "conflict");

    await ada.getByRole("button", {name: "Save this text"}).click();
    await expect(ada.getByText("This file changed while you were editing it")).toBeHidden();
    await expect(ada.getByText("Unsaved changes")).toBeHidden();
});

test("uploads a file and explains a managed one", async ({ada}) => {
    await openInstance(ada, "Files");

    await ada.getByLabel("Choose files to upload").setInputFiles({
        name: "chart.bin",
        mimeType: "application/octet-stream",
        buffer: Buffer.alloc(300_000, 7),
    });

    await expect(ada.getByText("Uploads finished")).toBeVisible();
    await expect(ada.getByRole("link", {name: "chart.bin"})).toBeVisible();

    const pending = ada.waitForEvent("download");

    await ada.getByRole("button", {name: "Actions for chart.bin"}).click();
    await ada.getByRole("menuitem", {name: "Download"}).click();

    expect((await pending).suggestedFilename()).toBe("chart.bin");

    await ada.getByRole("button", {name: "Actions for index.txt"}).click();
    await ada.getByRole("menuitem", {name: "Delete"}).click();
    await expect(ada.getByText("This file comes from the configuration")).toBeVisible();
    await ada.getByRole("button", {name: "Cancel"}).click();
    await capture(ada, "files");
});
