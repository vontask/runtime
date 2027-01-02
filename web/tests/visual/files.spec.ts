/** What the two views of an instance's files and the two sides of each file have to keep while somebody switches. */
import {expect, test, type Page} from "@playwright/test";

import {instances, uuid} from "./fixtures";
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
