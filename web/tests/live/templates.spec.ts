import {expect, type Locator, type Page} from "@playwright/test";

import {capture, openMenu, test} from "./session";

const SCRIPT = `#!/bin/ash
set -eu

cd /mnt/server

echo "Building \${VESSEL_NAME}"
echo "as delivered" > hull.txt

cat > server.sh <<'END'
echo "Moored \${VESSEL_NAME}"

while read -r line; do
    if [ "\${line}" = "cast off" ]; then
        exit 0
    fi
done
END
`;

const EGG = JSON.stringify({
    meta: {version: "PTDL_v2", update_url: null},
    name: "Small vessel",
    description: "Stands in for a game server.",
    features: ["eula"],
    docker_images: {BusyBox: "busybox:1.37.0"},
    startup: "sh server.sh",
    config: {files: "{}", startup: JSON.stringify({done: "Moored "}), logs: "{}", stop: "cast off"},
    scripts: {installation: {script: SCRIPT, container: "busybox:1.37.0", entrypoint: "/bin/ash"}},
    variables: [{
        name: "Vessel name",
        description: "Painted on the hull.",
        env_variable: "VESSEL_NAME",
        default_value: "",
        user_viewable: true,
        user_editable: true,
        rules: "required|string|between:3,20",
        field_type: "text",
    }],
});

function findInstance(page: Page): Locator {
    return page.getByRole("table", {name: "Instances"}).getByRole("row").filter({hasText: /dinghy-/});
}

async function readName(row: Locator): Promise<string> {
    return /dinghy-[\w-]+/.exec(await row.innerText())?.[0] ?? "";
}

async function openApplication(page: Page): Promise<void> {
    await page.goto("/tidewater");
    await page.getByRole("link", {name: "Dinghy", exact: true}).first().click();
    await page.getByRole("navigation", {name: "Environment"}).getByRole("link", {name: "Harbour trial"}).click();
}

async function openFiles(page: Page, directory: "Live directory" | "hold"): Promise<void> {
    await page.goto("/tidewater/instances");
    await findInstance(page).getByRole("link", {name: /^dinghy-/}).click();
    await page.getByRole("navigation", {name: "Instance", exact: true}).getByRole("link", {name: "Files"}).click();
    await page.getByRole("navigation", {name: "Directory"}).getByRole("link", {name: directory}).click();
}

async function createFile(page: Page, name: string, text: string): Promise<void> {
    await page.getByRole("button", {name: "New file"}).click();
    await page.getByRole("dialog").getByLabel("Name").fill(name);
    await page.getByRole("dialog").getByRole("button", {name: "Create"}).click();
    await page.locator(".cm-content").click();
    await page.keyboard.type(text);
    await page.getByRole("button", {name: "Save"}).click();
    await expect(page.getByText("Unsaved changes")).toBeHidden();
}

async function scale(page: Page, count: string): Promise<void> {
    const dialog = page.getByRole("dialog");

    await openApplication(page);
    await page.getByRole("button", {name: "Change", exact: true}).click();
    await dialog.getByLabel("Instances").fill(count);
    await dialog.getByRole("button", {name: "Save"}).click();
    await expect(dialog).toBeHidden();
}

test("imports an Egg, creates an application from it, and deploys it", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await ada.goto("/tidewater/templates");
    await ada.getByRole("link", {name: "Import an Egg"}).first().click();

    await ada.getByLabel("Choose an exported Egg").setInputFiles({
        name: "egg-small-vessel.json",
        mimeType: "application/json",
        buffer: Buffer.from(EGG),
    });

    await ada.getByRole("button", {name: "Read the Egg"}).click();

    // The report comes before anything is stored.
    await expect(ada.getByRole("heading", {name: "What became of the Egg"})).toBeFocused();
    await expect(ada.getByText("The script always starts with an empty directory")).toBeVisible();
    await expect(ada.getByText("Dialogs of the panels for these features do not exist.")).toBeVisible();
    await capture(ada, "egg-report");

    const other = await ada.context().newPage();

    await other.goto("/tidewater/templates");
    await expect(other.getByText("No templates", {exact: true})).toBeVisible();
    await other.close();

    await ada.getByRole("button", {name: "Save template"}).click();
    await ada.getByRole("link", {name: "Create application"}).click();
    await ada.getByLabel("Name", {exact: true}).fill("Dinghy");
    await expect(ada.getByText("Still needed: Vessel name")).toBeVisible();
    await ada.getByLabel("Vessel name").fill("Oh");
    await expect(ada.getByRole("button", {name: "Create and review"})).toBeDisabled();
    await ada.getByLabel("Vessel name").fill("Little Tern");
    await capture(ada, "template-apply");
    await ada.getByRole("button", {name: "Create and review"}).click();
    await ada.waitForURL("**/drafts/**");

    // BusyBox does not read STARTUP, and the report says that such an image needs a command.
    await openApplication(ada);
    await ada.getByRole("navigation", {name: "Dinghy pages"}).getByRole("link", {name: "Configuration"}).click();
    await ada.getByRole("searchbox", {name: "Find a file"}).fill("how it runs");
    await ada.getByRole("treeitem", {name: /How it runs/}).click();

    await ada.getByRole("region", {name: "Layers"}).getByRole("listitem").filter({hasText: /^Dinghy(?! in)/})
        .getByRole("button", {name: "Edit"}).click();

    await ada.getByText("JSON", {exact: true}).click();

    const editor = ada.locator(".cm-content").first();
    const layer = JSON.parse(await editor.innerText()) as Readonly<Record<string, unknown>>;

    expect(Object.keys(layer)).toEqual(["template"]);

    await editor.click();
    await ada.keyboard.press("Control+A");

    await ada.keyboard.insertText(JSON.stringify({
        ...layer,
        command: ["sh", "/home/container/server.sh"],
        volumes: [{name: "hold", mount: "/hold"}],
    }));

    await ada.getByRole("button", {name: "Save to draft"}).click();
    await expect(ada.getByText("sh /home/container/server.sh", {exact: true})).toBeVisible();
    await capture(ada, "template-workload");

    await ada.getByRole("complementary", {name: "Working draft"}).getByRole("link", {name: "Review"}).click();
    await ada.getByRole("button", {name: "Publish"}).click();
    await dialog.getByLabel("What changed and why").fill("Launch a dinghy from the imported template");
    await dialog.getByRole("button", {name: "Publish"}).click();
    await ada.waitForURL("**/revisions/**");

    await openApplication(ada);
    await ada.getByRole("button", {name: "Set up Harbour trial"}).click();
    await dialog.getByLabel("Agent labels").fill("region=au");
    await dialog.getByRole("button", {name: "Set up"}).click();
    await expect(dialog).toBeHidden();

    await ada.getByRole("button", {name: "Deploy to Harbour trial"}).click();
    await dialog.getByRole("button", {name: "Deploy"}).click();
    await ada.waitForURL("**/deployments/**");
    await expect(ada.getByRole("status").getByText("Deployed")).toBeVisible({timeout: 90_000});
});

test("reinstalls an instance, and replaces only what the installation produced", async ({ada}) => {
    await openFiles(ada, "Live directory");
    await ada.getByRole("link", {name: "hull.txt"}).click();
    await expect(ada.locator(".cm-content")).toContainText("as delivered");
    await ada.locator(".cm-content").click();
    await ada.keyboard.press("Control+Home");
    await ada.keyboard.type("scratched, not ");
    await ada.getByRole("button", {name: "Save"}).click();
    await expect(ada.getByText("Unsaved changes")).toBeHidden();

    await openFiles(ada, "Live directory");
    await createFile(ada, "crew.txt", "Two hands");
    await openFiles(ada, "hold");
    await createFile(ada, "cargo.txt", "Nine crates of rope");
    await capture(ada, "volume-file");

    await ada.goto("/tidewater/instances");

    const name = await readName(findInstance(ada));

    await openMenu(ada, `Actions for ${name}`, "Reinstall Run its installation again");
    await expect(ada.getByRole("dialog")).toContainText("The volume hold, and every file");
    await capture(ada, "reinstall");
    await ada.getByRole("dialog").getByRole("button", {name: "Reinstall"}).click();
    await ada.waitForURL("**/operations/**");

    await expect(ada.getByText("Building Little Tern")).toBeVisible({timeout: 60_000});
    await expect(ada.getByRole("status").getByText("Done", {exact: true})).toBeVisible({timeout: 60_000});
    await capture(ada, "reinstalled");

    await openFiles(ada, "Live directory");
    await expect(ada.getByRole("link", {name: "crew.txt"})).toBeVisible();
    await ada.getByRole("link", {name: "hull.txt"}).click();
    await expect(ada.locator(".cm-content")).toHaveText("as delivered");
});

test("gives the volume of a removed instance to a new one", async ({ada}) => {
    const dialog = ada.getByRole("dialog");

    await ada.goto("/tidewater/instances");

    const former = await readName(findInstance(ada));

    await scale(ada, "0");
    await expect(findInstance(ada)).toHaveCount(0, {timeout: 60_000});
    await scale(ada, "1");
    await expect(findInstance(ada).getByText("Ready", {exact: true})).toBeVisible({timeout: 90_000});

    const name = await readName(findInstance(ada));

    await openMenu(ada, `Actions for ${name}`, "Stop");
    await dialog.getByRole("button", {name: "Stop"}).click();
    await expect(findInstance(ada).getByText("Stopped", {exact: true})).toBeVisible({timeout: 60_000});

    await ada.goto("/tidewater/instances");
    await ada.getByRole("link", {name: "Retained data"}).click();
    await ada.getByRole("button", {name: `Use data of ${former}`}).click();
    await dialog.getByLabel("Instance that receives it").selectOption({label: name});
    await expect(dialog.getByText("The two volumes change places.")).toBeVisible();
    await capture(ada, "takeover");
    await dialog.getByRole("button", {name: "Use data"}).click();
    await ada.waitForURL("**/operations/**");
    await expect(ada.getByRole("status").getByText("Done", {exact: true})).toBeVisible({timeout: 60_000});

    await openFiles(ada, "hold");
    await ada.getByRole("link", {name: "cargo.txt"}).click();
    await expect(ada.locator(".cm-content")).toHaveText("Nine crates of rope");
});
