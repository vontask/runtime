/**
 * What axe cannot judge: keyboard paths, where focus goes, announcements, motion, and forced colours. The method is
 * described in `+docs/accessibility.md`.
 */
import {expect, test, type Locator, type Page} from "@playwright/test";

import {uuid} from "./fixtures";
import {MIXED, winter} from "./group-fixtures";
import {LOOPED, overtaken} from "./loop-fixtures";
import {encodeOutput, serve, type Overrides} from "./serve";
import {EGG} from "./template-fixtures";

const base = "/tidewater";
const north = uuid("northreach");
const state = `${base}/scopes/${north}/state?env=production`;
const configuration = `${base}/scopes/${north}/configuration?env=production`;

async function visit(page: Page, path: string, overrides?: Overrides): Promise<void> {
    await serve(page, overrides);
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

/** Waits for a scroll from the given place to begin and then stop changing for three frames. */
async function settleScroll(target: Locator, start: number): Promise<void> {
    await target.evaluate(async (element, began) => {
        let previous = began;
        let still = 0;

        for (let count = 0; count < 180; count++) {
            await new Promise<void>(resolve => requestAnimationFrame(() => resolve()));

            const current = element.scrollTop;

            still = current !== began && current === previous ? still + 1 : 0;
            previous = current;

            if (still >= 3) {
                return;
            }
        }
    }, start);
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

    const [first, second] = [1, 2].map(index => page.getByRole("checkbox").nth(index)) as [Locator, Locator];

    await tabTo(page, first);
    await page.keyboard.press("Space");
    await tabTo(page, second);
    await page.keyboard.press("Space");

    await expect(page.getByRole("status").filter({hasText: "2 instances selected"})).toBeVisible();

    const trigger = page.getByRole("button", {name: "Restart", exact: true});

    await trigger.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
});

test("returns focus to the menu button after a dialog opened from its menu", async ({page}) => {
    await visit(page, `${base}/agents/${uuid("syd-02")}`);

    const trigger = page.getByRole("button", {name: "Machine actions"});

    await tabTo(page, trigger);
    await page.keyboard.press("Enter");

    await expect(page.getByRole("menuitem").first()).toBeFocused();

    await page.keyboard.press("ArrowDown");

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
    await visit(page, `${base}/applications`);
    await page.waitForURL("**/scopes/**");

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

/** Lists one folder at a time instead of the tree, so that links lead through the files. */
async function explore(page: Page): Promise<void> {
    await page.addInitScript(() => localStorage.setItem("runtime.files.mode", "explorer"));
}

test("keeps focus in the configuration editor and brings it back", async ({page}) => {
    await explore(page);
    await visit(page, configuration);

    const row = page.getByRole("link", {name: "DATABASE_PASSWORD"});
    const heading = page.getByRole("heading", {level: 2, name: "DATABASE_PASSWORD"});

    await tabTo(page, page.getByRole("link", {name: "Variables"}));
    await page.keyboard.press("Enter");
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

    test("moves focus with the entry that replaces the list", async ({page}) => {
        await visit(page, configuration);

        const row = page.getByRole("link", {name: "DATABASE_PASSWORD"});

        await tabTo(page, page.getByRole("link", {name: "Variables"}));
        await page.keyboard.press("Enter");
        await tabTo(page, row);
        await page.keyboard.press("Enter");

        await expect(page.getByRole("heading", {level: 2, name: "DATABASE_PASSWORD"})).toBeFocused();

        await page.getByRole("navigation", {name: "Folder"}).getByRole("link", {name: "Variables"}).press("Enter");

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

        const secret = page.getByRole("treeitem", {name: /DATABASE_PASSWORD/});

        await page.getByRole("treeitem", {name: "Variables"}).click();
        await secret.click();

        await expect(secret).toHaveCSS("outline-style", "solid");

        await page.screenshot({animations: "disabled", path: "../.data/screenshots/forced-colours.png"});
    });

    test("keeps borders around fields and dialogs", async ({page}) => {
        await visit(page, `${base}/agents/${uuid("syd-02")}`);
        await page.getByRole("button", {name: "Machine actions"}).click();
        await page.getByRole("menuitem", {name: "Rename"}).click();

        const dialog = page.getByRole("dialog");

        await expect(dialog).toHaveCSS("border-top-width", "1px");
        await expect(dialog.getByLabel("Name")).toHaveCSS("border-top-width", "1px");
        await expect(dialog.getByLabel("Name")).toHaveCSS("outline-style", "solid");

        await page.screenshot({animations: "disabled", path: "../.data/screenshots/forced-colours-dialog.png"});
    });
});

const peer = `${base}/instances/${uuid("instance/north/production/1")}`;

function output(text: string, count: number, start: number): string {
    const lines = Array.from({length: count}, (_, index) => ({
        position: start + index,
        at: "2026-12-01T02:00:00Z",
        stream: "stdout" as const,
        text: `${text} ${index}`,
        dropped: 0,
    }));

    return encodeOutput({lines, next: start + count, lost: false, earlier: false});
}

test("holds the output still for a reader, and returns to the newest from the keyboard", async ({page}) => {
    await visit(page, `${peer}/console`);

    const log = page.getByRole("log");

    await expect(page.getByText("Autosave finished")).toBeInViewport();
    await tabTo(page, log);
    await expectOutline(page);

    const start = await log.evaluate(element => element.scrollTop);

    await page.keyboard.press("PageUp");
    await expect(page.getByText("Paused")).toBeVisible();

    // The browser scrolls smoothly for a key, so the place is known only once that has ended.
    await settleScroll(log, start);

    const top = await log.evaluate(element => element.scrollTop);

    await page.evaluate(event => window.pushConsole(event), output("later", 40, 400));
    await expect(page.getByRole("button", {name: "40 lines below"})).toBeVisible();

    expect(Math.abs(await log.evaluate(element => element.scrollTop) - top)).toBeLessThan(2);

    await tabTo(page, page.getByRole("button", {name: "40 lines below"}));
    await page.keyboard.press("Enter");

    await expect(page.getByText("later 39", {exact: true})).toBeInViewport();
    await expect(log).toBeFocused();
    await expect(page.getByRole("status").filter({hasText: "Live"})).toBeVisible();
});

test("draws only what is visible while output floods in", async ({page}) => {
    await visit(page, `${peer}/console`);
    await expect(page.getByText("Autosave finished")).toBeVisible();

    await page.evaluate(events => events.forEach(event => window.pushConsole(event)), Array.from(
        {length: 60},
        (_, index) => output(`flood ${index}`, 500, 1000 + index * 500),
    ));

    await expect(page.getByText("flood 59 499", {exact: true})).toBeInViewport();

    expect(await page.getByRole("log").locator("[data-key]").count()).toBeLessThan(120);
});

test("continues after a lost connection where the output stopped", async ({page}) => {
    await visit(page, `${peer}/console`);
    await expect(page.getByText("Autosave finished")).toBeVisible();

    await page.evaluate(() => window.dropConsole());
    await expect(page.getByRole("status").filter({hasText: "Reconnecting"})).toBeVisible();
    await expect(page.getByRole("status").filter({hasText: "Live"})).toBeVisible();

    expect(await page.evaluate(() => window.consoleRequests)).toEqual([null, "368"]);

    await expect(page.getByText("Autosave finished")).toBeVisible();
});

test("recalls earlier commands, announces what follows one, and stores none", async ({page}) => {
    await serve(page, {[`POST instances/${uuid("instance/north/production/1")}/console/commands`]: {}});
    await page.goto(`${peer}/console`);

    const command = page.getByLabel("Command", {exact: true});

    await command.fill("say secret-greeting");
    await page.keyboard.press("Enter");
    await expect(command).toHaveValue("");
    await page.evaluate(event => window.pushConsole(event), output("heard", 2, 400));
    await expect(page.getByRole("status").filter({hasText: "heard 1"})).toBeAttached();

    await page.getByRole("link", {name: "Files", exact: true}).click();
    await page.getByRole("link", {name: "Console", exact: true}).click();
    await command.fill("draft");
    await page.keyboard.press("ArrowUp");
    await expect(command).toHaveValue("say secret-greeting");
    await page.keyboard.press("ArrowDown");
    await expect(command).toHaveValue("draft");

    const stored = await page.evaluate(() => JSON.stringify([{...localStorage}, {...sessionStorage}, history.state]));

    expect(stored).not.toContain("secret-greeting");
});

test("warns before unsaved text is lost, and moves focus with the folder", async ({page}) => {
    await explore(page);
    await visit(page, `${peer}/files`);

    const link = page.getByRole("link", {name: "notes.txt"});

    await tabTo(page, link);
    await page.keyboard.press("Enter");
    await expect(page.locator("[aria-current=page]", {hasText: "notes.txt"})).toBeFocused();

    await page.locator(".cm-content").click();
    await page.keyboard.type("Mine. ");
    await page.getByRole("navigation", {name: "Folder"}).getByRole("link", {name: "All files"}).click();
    await expect(link).toBeFocused();

    // The text waits for its file, and only leaving all of the files gives it up.
    await page.keyboard.press("Enter");
    await expect(page.locator(".cm-content")).toContainText("Mine. ");

    const overview = page.getByRole("navigation", {name: "Instance"}).getByRole("link", {name: "Overview"});

    await overview.click();
    await expect(page.getByRole("dialog", {name: "Leave without saving?"})).toContainText("notes.txt");
    await page.getByRole("button", {name: "Keep editing"}).click();
    await expect(page.locator(".cm-content")).toContainText("Mine. ");

    await overview.click();
    await page.getByRole("button", {name: "Leave", exact: true}).click();
    await expect(page).toHaveURL(/\/overview/);
});

test("keeps focus in the volumes when one is added and removed again", async ({page}) => {
    await visit(page, `${configuration}&item=workload:workload`);
    await page.getByRole("region", {name: "Layers"}).getByRole("button", {name: "Edit"}).click();

    const volumes = page.getByRole("region", {name: "Volumes"});

    await tabTo(page, volumes.getByRole("button", {name: "Add volume"}));
    await page.keyboard.press("Enter");
    await expect(volumes.getByRole("group", {name: "Volume 3"}).getByLabel("Name")).toBeFocused();

    await tabTo(page, volumes.getByRole("button", {name: "Remove volume 3"}));
    await page.keyboard.press("Enter");
    await expect(volumes.getByRole("group")).toHaveCount(2);

    expect(await volumes.evaluate(element => element.contains(document.activeElement))).toBe(true);
});

test("moves to the report of an Egg, and back to where it was requested", async ({page}) => {
    await visit(page, `${base}/templates/import`);
    await page.getByLabel("Egg", {exact: true}).fill(EGG);
    await tabTo(page, page.getByRole("button", {name: "Read the Egg"}));
    await page.keyboard.press("Enter");
    await expect(page.getByRole("heading", {name: "What became of the Egg"})).toBeFocused();

    await tabTo(page, page.getByRole("button", {name: "Back to the Egg"}));
    await page.keyboard.press("Enter");
    await expect(page.getByRole("button", {name: "Read the Egg"})).toBeFocused();
    await expect(page.getByLabel("Egg", {exact: true})).toHaveValue(EGG);
});

test("reads and opens included entries from the keyboard, one level at a time", async ({page}) => {
    await serve(page, MIXED);
    await page.goto(`${base}/scopes/${winter.id}/state`);

    const tree = page.getByRole("tree", {name: "Applications"});
    const included = tree.getByRole("treeitem", {name: "Survival. Belongs to Game servers"});

    await expect(included).toHaveAttribute("aria-expanded", "false");
    await tabTo(page, tree.getByRole("treeitem", {name: "Winter event"}));
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await expect(included).toBeFocused();

    await page.keyboard.press("ArrowRight");
    await expect(included).toHaveAttribute("aria-expanded", "true");
    await page.keyboard.press("ArrowRight");
    await expect(tree.getByRole("treeitem", {name: "Northreach"}).last()).toBeFocused();

    await page.keyboard.press("Enter");
    await page.waitForURL(`**/scopes/${north}/**`);
    await expect(tree.locator("[aria-selected=true]")).toHaveCount(1);
});

test("offers from the menu of an entry what dragging does, and returns focus", async ({page}) => {
    await serve(page, MIXED);
    await page.goto(`${base}/scopes/${winter.id}/state`);

    const trigger = page.getByRole("tree").getByRole("button", {name: "Actions for Winter event"});

    await tabTo(page, trigger);
    await page.keyboard.press("Enter");
    await expect(page.getByRole("menuitem", {name: "Add to group"})).toBeVisible();
    await page.getByRole("menuitem", {name: "Move"}).press("Enter");

    await expect(page.getByRole("dialog", {name: "Move Winter event"})).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
});

test("decides about a live change from the keyboard, and returns focus when that is called off", async ({page}) => {
    await visit(page, `${base}/loop/changes/${overtaken.id}`, LOOPED);

    const trigger = page.getByRole("button", {name: "Publish to configuration"}).first();

    await tabTo(page, trigger);
    await expectOutline(page);
    await page.keyboard.press("Enter");

    const dialog = page.getByRole("dialog");

    await expect(dialog.getByLabel("Reason")).toBeFocused();
    await expect(dialog.getByRole("button", {name: "Publish"})).toBeDisabled();

    await page.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
});

test("announces how many live changes are chosen", async ({page}) => {
    await visit(page, `${base}/loop`, LOOPED);

    // The first box selects every row.
    const boxes = page.getByRole("main").getByRole("checkbox");

    await tabTo(page, boxes.nth(1));
    await page.keyboard.press("Space");
    await tabTo(page, boxes.nth(2));
    await page.keyboard.press("Space");

    await expect(page.getByRole("status").filter({hasText: "2 edits selected"})).toBeVisible();
});

test("keeps focus in the discovery rules while they are moved and removed", async ({page}) => {
    await visit(page, `${base}/policies/${uuid("policy/loop")}`, LOOPED);

    const second = page.getByRole("button", {name: "Move rule 2 up"});

    await second.focus();
    await page.keyboard.press("Enter");

    // The rule is the first one now, so it can only move down again.
    await expect(page.getByRole("button", {name: "Move rule 1 down"})).toBeFocused();
    await expectOutline(page);

    await page.getByRole("button", {name: "Remove rule 1"}).focus();
    await page.keyboard.press("Enter");

    await expect(page.getByRole("list", {name: "Discovery rules"})).toBeFocused();
});

test.describe("on a short screen", () => {
    test.use({viewport: {width: 390, height: 500}});

    test("brings the list a notice links to into view", async ({page}) => {
        await serve(page, MIXED);
        await page.goto(`${base}/scopes/${winter.id}/configuration`);
        await page.getByRole("link", {name: "The 4 that are only included"}).click();

        await expect(page.getByRole("heading", {name: "Also included"})).toBeInViewport();
    });
});
