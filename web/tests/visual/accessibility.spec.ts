/**
 * What axe cannot judge: keyboard paths, where focus goes, announcements, motion, and forced colours. The method is
 * described in `+docs/accessibility.md`.
 */
import {expect, test, type Locator, type Page} from "@playwright/test";

import {uuid} from "./fixtures";
import {serve} from "./serve";

const base = "/tidewater";
const north = uuid("northreach");
const state = `${base}/scopes/${north}/state?env=production`;
const configuration = `${base}/scopes/${north}/configuration?env=production`;

async function visit(page: Page, path: string): Promise<void> {
    await serve(page);
    await page.goto(path);

    await expect(page.getByRole("heading", {level: 1})).toBeVisible();
    await expect(page.locator("[role=status][aria-label]")).toHaveCount(0);
}

/** Presses Tab until the target has focus, as a keyboard user would. */
async function tabTo(page: Page, target: Locator): Promise<void> {
    await expect(target).toBeVisible();

    for (let count = 0; count < 120; count++) {
        if (await target.evaluate(element => element === document.activeElement)) {
            return;
        }

        await page.keyboard.press("Tab");
    }

    throw new Error("Tab never reached the target.");
}

/** Whether the focused element is drawn differently enough to be found. */
async function expectOutline(page: Page): Promise<void> {
    const width: number = await page.evaluate(() => {
        const marked = document.activeElement?.closest("label:focus-within") ?? document.activeElement;
        const style: CSSStyleDeclaration = getComputedStyle(marked!);

        return style.outlineStyle === "none" && style.boxShadow === "none" ? 0 : 1;
    });

    expect(width, "a visible focus indicator").toBe(1);
}

test("starts with a link that skips to the content", async ({page}) => {
    await visit(page, state);
    await page.keyboard.press("Tab");

    const skip = page.getByRole("link", {name: "Skip to content"});

    await expect(skip).toBeFocused();
    await expect(skip).toBeInViewport();

    await page.keyboard.press("Enter");

    await expect(page.locator("main")).toBeFocused();
});

test("returns focus to the button that opened a dialog, and keeps it inside until then", async ({page}) => {
    await visit(page, state);

    const trigger = page.getByRole("button", {name: "Deploy to Production"});

    await tabTo(page, trigger);
    await expectOutline(page);
    await page.keyboard.press("Enter");

    const dialog = page.getByRole("dialog");

    await expect(dialog).toBeVisible();

    for (let count = 0; count < 12; count++) {
        await page.keyboard.press("Tab");

        expect(await dialog.evaluate(element => element.contains(document.activeElement))).toBe(true);
    }

    await page.keyboard.press("Escape");

    await expect(dialog).toBeHidden();
    await expect(trigger).toBeFocused();
});

test("chooses instances from the keyboard, announces how many, and returns focus", async ({page}) => {
    await visit(page, `${base}/instances?env=production`);

    const [first, second] = [page.getByRole("checkbox").nth(0), page.getByRole("checkbox").nth(1)];

    await tabTo(page, first);
    await page.keyboard.press("Space");
    await tabTo(page, second);
    await page.keyboard.press("Space");

    await expect(page.getByRole("status").filter({hasText: "2 instances chosen"})).toBeVisible();

    const trigger = page.getByRole("button", {name: "Restart", exact: true});

    await trigger.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
});

test("returns focus to the menu button after a dialog opened from its menu", async ({page}) => {
    await visit(page, `${base}/agents/${uuid("syd-02")}`);

    const trigger = page.getByRole("button", {name: "Agent actions"});

    await tabTo(page, trigger);
    await page.keyboard.press("Enter");

    await expect(page.getByRole("menuitem", {name: "Rename"})).toBeFocused();

    await expectOutline(page);
    await page.keyboard.press("Enter");

    await expect(page.getByRole("dialog").getByLabel("Name")).toBeFocused();

    await page.keyboard.press("Escape");

    await expect(trigger).toBeFocused();
});

test("opens search from the keyboard and returns focus afterwards", async ({page}) => {
    await visit(page, state);

    const trigger = page.getByRole("button", {name: /^Search/});

    await tabTo(page, trigger);
    await page.keyboard.press("Enter");

    await expect(page.getByRole("dialog").getByRole("combobox")).toBeFocused();

    await page.keyboard.press("Escape");

    await expect(trigger).toBeFocused();

    // A shortcut of one character would fire for dictated words.
    await page.keyboard.press("/");

    await expect(page.getByRole("dialog")).toBeHidden();
});

test("moves through the application tree with arrow keys", async ({page}) => {
    await visit(page, base);

    const tree = page.getByRole("tree", {name: "Applications"});

    await tabTo(page, tree.getByRole("treeitem").first());
    await page.keyboard.press("ArrowDown");

    const second = tree.getByRole("treeitem").nth(1);

    await expect(second).toBeFocused();

    await expectOutline(page);
    await page.keyboard.press("Enter");
    await page.waitForURL("**/scopes/**");
    await page.keyboard.press("End");

    await expect(tree.getByRole("treeitem").last()).toBeFocused();
});

test("publishes a draft from the keyboard", async ({page}) => {
    await visit(page, `${base}/drafts/${uuid("draft")}`);
    await tabTo(page, page.getByRole("button", {name: "Publish", exact: true}));
    await page.keyboard.press("Enter");

    const dialog = page.getByRole("dialog");

    await tabTo(page, dialog.getByLabel("What changed and why"));
    await page.keyboard.type("Raise player limits");
    await tabTo(page, dialog.getByRole("button", {name: "Publish"}));
    await expectOutline(page);
});

test("keeps focus in the configuration editor and brings it back", async ({page}) => {
    await visit(page, configuration);

    const row = page.getByRole("button", {name: /DATABASE_PASSWORD/});
    const heading = page.getByRole("heading", {level: 2, name: "DATABASE_PASSWORD"});

    await tabTo(page, row);
    await page.keyboard.press("Enter");
    await tabTo(page, page.getByRole("button", {name: /^(Edit|Set here)$/}).first());
    await page.keyboard.press("Enter");

    await expect(heading).toBeFocused();

    await tabTo(page, page.getByRole("button", {name: "Cancel"}));
    await page.keyboard.press("Enter");

    await expect(heading).toBeFocused();
});

test.describe("on a narrow screen", () => {
    test.use({viewport: {width: 390, height: 844}});

    test("moves focus with the pane that replaces the list", async ({page}) => {
        await visit(page, configuration);

        const row = page.getByRole("button", {name: /DATABASE_PASSWORD/});

        await tabTo(page, row);
        await page.keyboard.press("Enter");

        await expect(page.getByRole("heading", {level: 2, name: "DATABASE_PASSWORD"})).toBeFocused();

        await page.getByRole("button", {name: "All items"}).press("Enter");

        await expect(row).toBeFocused();
    });
});

test("announces a rollout's state with its progress", async ({page}) => {
    await visit(page, `${base}/deployments/${uuid("deployment/north")}`);

    // A status region is read as a whole, so the state and the count are heard together.
    await expect(page.getByRole("status").filter({hasText: /of \d+/})).toContainText("Rolling out1 of 3");
});

test.describe("with reduced motion", () => {
    test.use({contextOptions: {reducedMotion: "reduce"}});

    test("stops every animation after its first frame", async ({page}) => {
        await visit(page, `${base}/deployments/${uuid("deployment/north")}`);

        const moving = await page.evaluate(() => document.getAnimations().filter(animation => {
            const {duration, iterations} = animation.effect!.getComputedTiming();

            return Number(duration) * (iterations ?? 1) > 1;
        }).length);

        expect(moving).toBe(0);
    });
});

test.describe("with forced colours", () => {
    test.use({contextOptions: {forcedColors: "active"}});

    test("marks the selection and outlines what backgrounds separated", async ({page}) => {
        await visit(page, configuration);

        const tab = page.getByRole("navigation", {name: "Environment"}).getByRole("link", {name: "Production"});

        await expect(tab).toHaveCSS("outline-style", "solid");
        await expect(page.getByRole("navigation", {name: "Environment"}).locator("[aria-current]")).toHaveCount(1);

        await page.getByRole("button", {name: /DATABASE_PASSWORD/}).click();

        await expect(page.getByRole("button", {name: /DATABASE_PASSWORD/})).toHaveCSS("outline-style", "solid");

        await page.screenshot({path: "../.data/screenshots/forced-colours.png"});
    });

    test("keeps borders around fields and dialogs", async ({page}) => {
        await visit(page, `${base}/agents/${uuid("syd-02")}`);
        await page.getByRole("button", {name: "Agent actions"}).click();
        await page.getByRole("menuitem", {name: "Rename"}).click();

        const dialog = page.getByRole("dialog");

        await expect(dialog).toHaveCSS("border-top-width", "1px");
        await expect(dialog.getByLabel("Name")).toHaveCSS("border-top-width", "1px");
        await expect(dialog.getByLabel("Name")).toHaveCSS("outline-style", "solid");

        await page.screenshot({path: "../.data/screenshots/forced-colours-dialog.png"});
    });
});
