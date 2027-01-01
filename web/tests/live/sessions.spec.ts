import {randomUUID} from "node:crypto";
import {readFile} from "node:fs/promises";
import {gunzipSync, gzipSync} from "node:zlib";

import {expect, type Page} from "@playwright/test";

import {capture, refusals, test} from "./session";

async function openInstance(page: Page, view: "Console" | "Files"): Promise<void> {
    await page.goto("/tidewater/instances");
    await page.getByRole("table", {name: "Instances"}).getByRole("link", {name: /^web-/}).first().click();
    await page.getByRole("navigation", {name: "Instance", exact: true}).getByRole("link", {name: view}).click();
}

/** Packs many small files, because the agent waits for the disk after each one that it writes. */
function packFiles(count: number): Buffer {
    const blocks: Buffer[] = [];

    for (let number = 0; number < count; number++) {
        const header = Buffer.alloc(512);

        header.write(`crate-${number}.txt`, 0);
        header.write("0000644\0", 100);
        header.write("0000000\0", 108);
        header.write("0000000\0", 116);
        header.write("00000000007\0", 124);
        header.write("00000000000\0", 136);
        header.write("        0", 148);
        header.write("ustar\u000000", 257);

        const sum: number = header.reduce((total, value) => total + value, 0);

        header.write(`${sum.toString(8).padStart(6, "0")}\0 `, 148);

        const content = Buffer.alloc(512);

        content.write("ballast");
        blocks.push(header, content);
    }

    return gzipSync(Buffer.concat([...blocks, Buffer.alloc(1024)]));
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

test("copies a folder in the background, finds the job after a reload, and cancels it", async ({ada}) => {
    const jobs = ada.getByRole("region", {name: "File jobs"});
    const crates = 300;

    await openInstance(ada, "Files");

    await ada.getByLabel("Choose files to upload").setInputFiles({
        name: "crates.tar.gz",
        mimeType: "application/gzip",
        buffer: packFiles(crates),
    });

    await expect(ada.getByText("Uploads finished")).toBeVisible();

    const listed = ada.waitForResponse(/\/file-jobs\?/);

    await ada.reload();

    const address = new URL((await listed).url());
    const root: string = address.href.replace(/\/file-jobs\?.*$/, "");
    const start: string = `${root}/instances/${address.searchParams.get("instanceId")}/files/jobs`;

    /** Runs a job that only prepares the test, and returns how many milliseconds it took. */
    async function prepare(body: Readonly<Record<string, string>>): Promise<number> {
        const begun = Date.now();

        const answer = await ada.request.post(start, {
            data: body,
            headers: {"Idempotency-Key": randomUUID(), "Origin": address.origin},
        });

        expect(answer.status(), await answer.text()).toBe(202);

        const {id} = await answer.json() as {id: string};

        await expect.poll(async () => {
            const current = await ada.request.get(`${root}/file-jobs/${id}`);

            return (await current.json() as {state: string}).state;
        }, {timeout: 60_000, intervals: [100]}).toBe("succeeded");

        return Date.now() - begun;
    }

    await prepare({action: "extract", path: "crates.tar.gz", target: "hold/0"});

    // A disk decides how long a copy takes, so the folder grows until copying it takes long enough to look at the job.
    let parts = 1;

    while (parts < 64 && await prepare({action: "copy", path: "hold", target: `spare-${parts}`}) < 10_000) {
        await prepare({action: "copy", path: `spare-${parts}`, target: `hold/${parts}`});

        parts *= 2;
    }

    await ada.reload();

    await ada.getByRole("button", {name: "Actions for hold", exact: true}).click();
    await ada.getByRole("menuitem", {name: "Copy"}).click();
    await ada.getByRole("dialog").getByLabel("Name").fill("lighter");
    await ada.getByRole("dialog").getByRole("button", {name: "Copy"}).click();

    // The dialog closes while the job goes on, and the page knows it again after a reload.
    await expect(ada.getByRole("dialog")).toBeHidden();
    await ada.reload();
    await expect(jobs.getByText("1 file job is running. It goes on when you leave this page.")).toBeVisible();
    await expect(jobs.getByRole("progressbar", {name: "Progress: Copy hold to lighter"})).toBeVisible();
    await expect(jobs.getByText(/^[\d,]+ (of [\d,]+ )?entries, /).first()).toBeVisible();

    await jobs.getByRole("button", {name: "Cancel: Copy hold to lighter"}).click();
    await expect(jobs.getByText("Cancelled", {exact: true})).toBeVisible();
    await capture(ada, "file-job");
    await expect(ada.getByRole("link", {name: "lighter/"})).toBeHidden();

    // A short job answers in its dialog, and the listing follows.
    await ada.getByRole("button", {name: "Actions for crates.tar.gz"}).click();
    await ada.getByRole("menuitem", {name: "Delete"}).click();
    await ada.getByRole("dialog").getByRole("button", {name: "Delete"}).click();
    await expect(ada.getByText("crates.tar.gz deleted", {exact: true})).toBeVisible();
    await expect(ada.getByRole("link", {name: "crates.tar.gz"})).toBeHidden();
});
