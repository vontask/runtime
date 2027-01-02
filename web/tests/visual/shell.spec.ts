/** The frame around every page: its navigation, its panels, and how the pointer behaves in it. */
import {expect, test, type Page} from "@playwright/test";

import {uuid} from "./fixtures";
import {FLEET, fleetInstances} from "./fleet-fixtures";
import {serve, type Overrides} from "./serve";

const base = "/tidewater";
const north = `${base}/scopes/${uuid("northreach")}/state`;
const OUTPUT = "../.data/screenshots/shell";

async function visit(page: Page, path: string, overrides?: Overrides): Promise<void> {
    await serve(page, overrides);
    await page.goto(path);

    await expect(page.getByRole("heading", {level: 1})).toBeVisible();
}

async function capture(page: Page, name: string): Promise<void> {
    await page.screenshot({animations: "disabled", path: `${OUTPUT}/${name}.png`});
}

test("lists the sections of the current area, and marks the page", async ({page}) => {
    await visit(page, `${base}/bulk-operations`);

    const sidebar = page.getByRole("navigation", {name: "Workspace"});

    await expect(sidebar.locator("[aria-current=page]")).toHaveText("Bulk actions");
    await expect(sidebar.getByRole("link", {name: "Secrets"})).toHaveCount(0);

    await sidebar.getByRole("link", {name: "Applications"}).click();
    await page.waitForURL("**/scopes/**/state");

    await expect(sidebar.locator("[aria-current=page]")).toHaveText("All applications");
    await expect(page.getByRole("tree", {name: "Applications"})).toBeVisible();

    await page.goBack();

    await expect(sidebar.locator("[aria-current=page]")).toHaveText("Bulk actions");
});

test("remembers a collapsed sidebar and its width", async ({page}) => {
    await visit(page, base);

    const handle = page.getByRole("separator", {name: "Resize sidebar"});
    const width = Number(await handle.getAttribute("aria-valuenow"));
    const box = (await handle.boundingBox())!;

    await page.mouse.move(box.x + 3, 400);
    await page.mouse.down();
    await page.mouse.move(box.x + 43, 400, {steps: 4});
    await page.mouse.up();

    await expect(handle).toHaveAttribute("aria-valuenow", String(width + 40));

    await page.keyboard.press("Control+b");

    await expect(handle).toHaveCount(0);

    await page.reload();

    await expect(page.getByRole("button", {name: "Show sidebar"})).toBeVisible();
    await page.getByRole("navigation", {name: "Workspace"}).getByRole("link", {name: "Deployments"}).hover();
    await expect(page.getByRole("tooltip")).toHaveText("Deployments");
    await capture(page, "collapsed");

    await page.keyboard.press("Control+b");

    await expect(handle).toHaveAttribute("aria-valuenow", String(width + 40));
});

test("adds a switch of environment to the history", async ({page}) => {
    await visit(page, north);

    const control = page.getByRole("navigation", {name: "Environment"});

    await control.getByRole("link", {name: "Staging"}).click();

    await expect(page).toHaveURL(/env=staging/);

    await page.goBack();

    await expect(control.locator("[aria-current]")).toHaveText("All environments");
});

test("opens the menu of a resource, and keeps the browser's own where it is useful", async ({page}) => {
    await visit(page, north);

    const entry = page.getByRole("treeitem", {name: "Arena", exact: true});

    await entry.click({button: "right"});

    await expect(page.getByRole("menu")).toBeVisible();

    await capture(page, "context-menu");
    await page.keyboard.press("Escape");

    const prevented = (selector: string): Promise<boolean> => page.evaluate(target =>
        !document.querySelector(target)!.dispatchEvent(
            new MouseEvent("contextmenu", {bubbles: true, cancelable: true, button: 2}),
        ), selector);

    expect(await prevented("header[data-chrome]"), "empty space in the top bar").toBe(true);
    expect(await prevented("main h1"), "text").toBe(false);
    expect(await prevented("nav[aria-label=Workspace] a"), "a link").toBe(false);
    expect(await prevented("input"), "a field").toBe(false);
});

test("does not drag text, links, or icons", async ({page}) => {
    await visit(page, north);

    const prevented = await page.evaluate(() => ["main h1", "nav[aria-label=Workspace] a", "header svg"].map(target =>
        !document.querySelector(target)!.dispatchEvent(new DragEvent("dragstart", {bubbles: true, cancelable: true}))));

    expect(prevented).toEqual([true, true, true]);
});

test("finds instances and settings from the search", async ({page}) => {
    await visit(page, base, FLEET);

    await page.keyboard.press("Control+k");
    await capture(page, "search");
    await page.keyboard.type("encryption");

    await expect(page.getByRole("option", {name: /Encryption keys/})).toBeVisible();

    await page.keyboard.press("Enter");

    await expect(page).toHaveURL(/settings\/keys/);
});

test("shows a busy workspace", async ({page}) => {
    await visit(page, `${base}/instances`, FLEET);
    await capture(page, "fleet");
});

test.describe("in a narrow window", () => {
    test.use({viewport: {width: 390, height: 844}, hasTouch: true});

    test("draws the navigation and the applications over the page", async ({page}) => {
        await visit(page, north);

        await page.getByRole("button", {name: "Show applications"}).click();

        await expect(page.getByRole("dialog").getByRole("tree", {name: "Applications"})).toBeVisible();

        await capture(page, "narrow-applications");
        await page.keyboard.press("Escape");
        await page.getByRole("button", {name: "Show sidebar"}).click();

        await capture(page, "narrow-sidebar");
        await page.getByRole("dialog").getByRole("link", {name: "Activity"}).click();

        await expect(page.getByRole("dialog")).toHaveCount(0);
        await expect(page).toHaveURL(/activity/);
    });

    test("puts the pages of an application into a menu where the tabs do not fit", async ({page}) => {
        await visit(page, north);

        const pages = page.getByRole("navigation", {name: "Northreach pages"});

        await expect(pages.getByRole("link")).toHaveCount(0);
        await pages.getByRole("button", {name: /^Overview/}).click();
        await capture(page, "narrow-pages");
        await page.getByRole("menuitem", {name: "Settings"}).click();

        await expect(page).toHaveURL(/settings/);
        await expect(pages.getByRole("button", {name: /^Settings/})).toBeVisible();
    });
});

test("starts the search at the first entry, even when the instances arrive late", async ({page}) => {
    await serve(page, {
        ...FLEET,
        instances: async () => {
            await new Promise(resolve => setTimeout(resolve, 1500));

            return {items: fleetInstances};
        },
    });

    await page.goto(`${base}/settings/environments`);
    await expect(page.getByRole("heading", {level: 1})).toBeVisible();
    await page.keyboard.press("Control+k");
    await expect(page.getByRole("option", {name: /northreach-production-1/})).toHaveAttribute("aria-selected", "true");
    await page.keyboard.press("ArrowDown");
    await expect(page.getByRole("option", {name: /northreach-production-2/})).toHaveAttribute("aria-selected", "true");
});
