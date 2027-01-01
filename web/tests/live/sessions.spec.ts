import {randomBytes} from "node:crypto";
import {readFile} from "node:fs/promises";
import {gunzipSync} from "node:zlib";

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
    await ada.getByRole("menuitem", {name: "Download", exact: true}).click();

    const chart = await pending;

    expect(chart.suggestedFilename()).toBe("chart.bin");
    expect((await readFile(await chart.path())).equals(Buffer.alloc(300_000, 7))).toBe(true);
    await expect(ada.getByRole("region", {name: "Downloads"}).getByText("chart.bin")).toBeVisible();

    await ada.getByRole("button", {name: "Actions for index.txt"}).click();
    await ada.getByRole("menuitem", {name: "Delete"}).click();
    await expect(ada.getByText("This file comes from the configuration")).toBeVisible();
    await ada.getByRole("button", {name: "Cancel"}).click();
    await capture(ada, "files");
});

test("continues an upload after the page was closed, and downloads a folder", async ({ada}) => {
    // Three parts of 16 MiB at most.
    const cargo = {name: "cargo.bin", mimeType: "application/octet-stream", buffer: Buffer.alloc(40 * 1024 * 1024, 9)};
    const parts = /\/transfers\/[^/]+\/content\?offset=\d+$/;
    const sent: string[] = [];

    await openInstance(ada, "Files");

    // Only the first part arrives.
    await ada.route(parts, route => route.request().url().endsWith("offset=0")
        ? route.continue()
        : new Promise(() => undefined));

    // Hashing the file in the browser takes a while on a busy machine.
    const first = ada.waitForResponse(parts, {timeout: 60_000});

    await ada.getByLabel("Choose files to upload").setInputFiles(cargo);

    const accepted = await first;

    expect(accepted.status()).toBe(200);

    // The server learns from the agent what has been stored, a moment after it has passed the part on.
    await expect.poll(async () => {
        const answer = await ada.request.get(accepted.url().replace(/content\?.*$/, "parts"));

        return (await answer.json() as {received: unknown[]}).received;
    }).toHaveLength(1);

    ada.once("dialog", dialog => void dialog.accept());
    await ada.reload();
    await ada.unroute(parts);

    ada.on("request", request => {
        if (request.method() === "PUT" && parts.test(request.url())) {
            sent.push(new URL(request.url()).searchParams.get("offset") ?? "");
        }
    });

    await ada.getByLabel("Choose files to upload").setInputFiles(cargo);
    await expect(ada.getByText("Uploads finished")).toBeVisible({timeout: 30_000});

    expect(sent.toSorted(), "the first part is not sent again").toEqual(["16777216", "33554432"]);

    const pending = ada.waitForEvent("download");

    await ada.getByRole("button", {name: "Download folder"}).click();

    const archive = await pending;

    expect(archive.suggestedFilename()).toMatch(/\.tar\.gz$/);

    const content: Buffer = gunzipSync(await readFile(await archive.path()));

    expect(content.includes("cargo.bin")).toBe(true);
    expect(content.length).toBeGreaterThan(cargo.buffer.length);

    await ada.getByRole("link", {name: "Transfers", exact: true}).click();
    await ada.getByText("Completed", {exact: true}).click();
    await expect(ada.getByText("cargo.bin")).toBeVisible();
    await capture(ada, "transfers");
});

test("compresses a folder in the background, finds the job after a reload, and cancels it", async ({ada}) => {
    // Content that cannot be compressed keeps the agent busy for long enough to look at the job.
    const cargo = {name: "ballast.bin", mimeType: "application/octet-stream", buffer: randomBytes(40 * 1024 * 1024)};
    const jobs = ada.getByRole("region", {name: "File jobs"});

    await openInstance(ada, "Files");

    await ada.getByRole("button", {name: "New folder"}).click();
    await ada.getByRole("dialog").getByLabel("Name").fill("hold");
    await ada.getByRole("dialog").getByRole("button", {name: "Create"}).click();
    await ada.getByRole("link", {name: "hold", exact: true}).click();

    await ada.getByLabel("Choose files to upload").setInputFiles(cargo);
    await expect(ada.getByText("Uploads finished")).toBeVisible({timeout: 30_000});

    const [, workspace, , instance] = new URL(ada.url()).pathname.split("/");
    const listed = ada.waitForResponse(/\/file-jobs\?/);

    await ada.reload();

    const api: string = new URL((await listed).url()).pathname.replace(/\/file-jobs$/, "");

    expect(workspace).toBe("tidewater");

    // The dialog copies one entry at a time, and the page is not what this prepares.
    const copies: string[] = await ada.evaluate(async ({root, count}) => {
        return Promise.all(Array.from({length: count}, async (_, number) => {
            const answer = await fetch(`${root}/files/jobs`, {
                method: "POST",
                headers: {"Content-Type": "application/json", "Idempotency-Key": crypto.randomUUID()},
                body: JSON.stringify({
                    action: "copy",
                    path: "hold/ballast.bin",
                    target: `hold/ballast-${number}.bin`,
                }),
            });

            return answer.ok ? (await answer.json() as {id: string}).id : `refused-${answer.status}`;
        }));
    }, {root: `${api}/instances/${instance}`, count: 15});

    for (const copy of copies) {
        await expect.poll(async () => {
            const answer = await ada.request.get(`${api}/file-jobs/${copy}`);

            return (await answer.json() as {state: string}).state;
        }, {timeout: 30_000}).toBe("succeeded");
    }

    await ada.getByRole("navigation", {name: "Instance", exact: true}).getByRole("link", {name: "Files"}).click();

    await ada.getByRole("button", {name: "Actions for hold"}).click();
    await ada.getByRole("menuitem", {name: "Compress"}).click();
    await ada.getByRole("dialog").getByLabel("Archive").fill("hold.tar.gz");
    await ada.getByRole("dialog").getByRole("button", {name: "Compress"}).click();

    // The dialog closes while the job goes on, and the page knows it again after a reload.
    await expect(ada.getByRole("dialog")).toBeHidden();
    await ada.reload();
    await expect(jobs.getByText("1 file job is running. It goes on when you leave this page.")).toBeVisible();
    await expect(jobs.getByRole("progressbar", {name: "Progress: Compress hold into hold.tar.gz"})).toBeVisible();
    await expect(jobs.getByText(/ of 17 entries, /)).toBeVisible();
    await capture(ada, "file-job");

    await jobs.getByRole("button", {name: "Cancel: Compress hold into hold.tar.gz"}).click();
    await expect(jobs.getByText("Cancelled", {exact: true})).toBeVisible();
    await expect(ada.getByRole("link", {name: "hold.tar.gz"})).toBeHidden();

    await ada.getByRole("button", {name: "Actions for hold"}).click();
    await ada.getByRole("menuitem", {name: "Delete"}).click();
    await ada.getByRole("dialog").getByRole("button", {name: "Delete"}).click();
    await expect(ada.getByRole("link", {name: "hold", exact: true})).toBeHidden();
});
