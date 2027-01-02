/** What the two views of an instance's files and the two sides of each file have to keep while somebody switches. */
import {expect, test, type Page} from "@playwright/test";

import {fileText, instances, uuid} from "./fixtures";
import {serve, type Overrides} from "./serve";

const files = `/tidewater/instances/${uuid("instance/north/production/1")}/files`;

async function visit(page: Page, path: string, overrides?: Overrides): Promise<void> {
    await serve(page, overrides);
    await page.goto(path);

    await expect(page.getByRole("heading", {level: 1})).toBeVisible();
    await expect(page.locator("[role=status][aria-label]")).toHaveCount(0);
}

test("keeps the file, its unsaved text, and the cursor across live files and configuration", async ({page}) => {
    await visit(page, `${files}?path=config&file=server.yaml`);

    const editor = page.locator(".cm-content");
    const live = page.getByRole("radio", {name: "Live files"});
    const configuration = page.getByRole("radio", {name: "Configuration"});

    await page.getByRole("button", {name: "Edit on this instance"}).click();
    await editor.getByText("view-distance").click();
    await page.keyboard.press("End");
    await page.keyboard.type("4");
    await expect(editor).toContainText("view-distance: 104");

    await configuration.check({force: true});
    await expect(page.getByRole("heading", {level: 2, name: "server.yaml"})).toBeVisible();
    await expect(page.getByText(/Edits go to your draft/)).toBeVisible();
    await expect(editor).toContainText("view-distance: 10");
    await expect(editor).not.toContainText("view-distance: 104");

    await live.check({force: true});
    await expect(editor).toContainText("view-distance: 104");
    await expect(page.getByText("Unsaved changes")).toBeVisible();

    // The cursor is where it was, so typing continues.
    await editor.focus();
    await page.keyboard.type("2");
    await expect(editor).toContainText("view-distance: 1042");
});

test("keeps the scroll position across live files and configuration", async ({page}) => {
    const keys: readonly string[] = Array.from({length: 300}, (_, index) => `  region-${index + 1}: ${index * 16}`);
    const text = `regions:\n${keys.join("\n")}\n`;
    const source = files.slice(files.indexOf("instances/"));

    await visit(page, `${files}?path=config&file=server.yaml`, {
        [`${source}/text`]: fileText("config/server.yaml", text),
    });

    await page.route(address => address.pathname.endsWith("/content"), route => route.fulfill({
        contentType: "application/octet-stream",
        body: text,
    }));

    const scroller = page.locator(".cm-scroller");
    const goal = 2400;

    /** Each side draws its own editor, which has to arrive at the same line as the one before. */
    async function expectPlace(): Promise<void> {
        await expect.poll(async () => Math.abs(await scroller.evaluate(element => element.scrollTop) - goal))
            .toBeLessThan(24);
    }

    await expect(scroller).toContainText("region-1:");

    await scroller.evaluate((element, top) => {
        element.scrollTop = top;
    }, goal);

    await expect(scroller).not.toContainText("region-1:");
    await expectPlace();

    await page.getByRole("radio", {name: "Configuration"}).check({force: true});
    await expect(page.getByText(/Edits go to your draft/)).toBeVisible();
    await expectPlace();

    await page.getByRole("radio", {name: "Live files"}).check({force: true});
    await expect(page.getByText(/Changes take effect at once/)).toBeVisible();
    await expectPlace();
});

test("offers the commands of the editor and of its file with the right mouse button", async ({page, context}) => {
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);
    await visit(page, `${files}?file=notes.txt`);

    const editor = page.locator(".cm-content");
    const sentence = "Ask Jonas about the market feed.";

    await editor.click();
    await page.keyboard.press("ControlOrMeta+a");
    await editor.getByText(sentence).click({button: "right", position: {x: 20, y: 8}});
    await expect(page.getByRole("menuitem", {name: "Rename or move"})).toBeVisible();
    await page.getByRole("menuitem", {name: /^Cut/}).click();
    await expect(editor).not.toContainText(sentence);
    await expect(editor).toBeFocused();

    await editor.click({button: "right"});
    await expect(page.getByRole("menuitem", {name: /^Copy (Ctrl|⌘)/})).toBeDisabled();
    await page.getByRole("menuitem", {name: /^Paste/}).click();
    await expect(editor).toContainText(sentence);

    await editor.click({button: "right"});
    await page.getByRole("menuitem", {name: /^Find/}).click();
    await expect(page.locator(".cm-search [main-field]")).toBeFocused();

    // The browser's own menu is not part of the page, so nothing opens here.
    await editor.click({button: "right", modifiers: ["Shift"]});
    await expect(page.getByRole("menu")).toHaveCount(0);
});

test("keeps the open folder and file when the view changes, and remembers the view", async ({page}) => {
    await visit(page, files);

    const tree = page.getByRole("tree", {name: "Files"});

    await tree.getByRole("treeitem", {name: "config"}).click();
    await tree.getByRole("treeitem", {name: /server\.yaml/}).click();
    await expect(page).toHaveURL(/path=config&file=server\.yaml/);

    await page.getByRole("radio", {name: "Explorer"}).check({force: true});
    await expect(tree).toHaveCount(0);
    await expect(page.getByRole("heading", {level: 2, name: "server.yaml"})).toBeVisible();

    await page.reload();
    await expect(page.getByRole("radio", {name: "Explorer"})).toBeChecked();

    await page.getByRole("radio", {name: "Tree"}).check({force: true});
    await expect(tree.getByRole("treeitem", {name: /server\.yaml/})).toHaveAttribute("aria-selected", "true");
});

test("replaces the list beside the tree with what deserves attention", async ({page}) => {
    const instance = instances.find(({id}) => files.includes(id))!;
    const drifted = ["config/server.yaml"];

    await visit(page, files, {
        [`instances/${instance.id}`]: {...instance, observed: {...instance.observed, drifted}},
    });

    const edited = page.getByRole("region", {name: "Edited on the machine"});

    await edited.getByRole("link", {name: "config/server.yaml"}).click();
    await expect(page.getByRole("heading", {level: 2, name: "server.yaml"})).toBeVisible();

    await page.getByRole("navigation", {name: "Folder"}).getByRole("link", {name: "All files"}).click();

    await expect(page.getByRole("region", {name: "Opened recently"}).getByRole("link", {name: "config/server.yaml"}))
        .toBeVisible();

    // Going back to the top hides the list that had the focus before, so the heading takes it.
    await expect(page.getByRole("heading", {level: 2, name: "All files"})).toBeFocused();
});

test("switches the application above its files", async ({page}) => {
    await visit(page, `/tidewater/scopes/${uuid("northreach")}/configuration`);
    await expect(page.getByRole("tree", {name: "Applications"})).toHaveCount(0);

    await page.getByRole("button", {name: /open another application or group/}).click();
    await page.getByRole("tree", {name: "Applications"}).getByRole("treeitem", {name: "Arena"}).first().click();

    await expect(page.getByRole("heading", {level: 1, name: "Arena"})).toBeVisible();
    await expect(page).toHaveURL(/configuration/);
    await expect(page.getByRole("tree", {name: "Applications"})).toHaveCount(0);
});

test("opens the menu of a tree entry with the right mouse button and from the keyboard", async ({page}) => {
    await visit(page, files);

    const notes = page.getByRole("treeitem", {name: "notes.txt"});

    await notes.click({button: "right"});
    await expect(page.getByRole("menuitem", {name: "Rename or move"})).toBeVisible();
    await page.keyboard.press("Escape");

    await notes.focus();
    await page.keyboard.press("Shift+F10");
    await expect(page.getByRole("menuitem", {name: "Rename or move"})).toBeVisible();
});
