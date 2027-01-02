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
    await expect(ada.getByRole("heading", {level: 1, name: "Extension packages"})).toBeVisible();
    await expect(ada.getByRole("heading", {name: "Installed packages"})).toBeVisible();
    await expect(ada.getByRole("complementary", {name: "Safe mode"})).toBeVisible();
});

test("hostile package files stay sandboxed and direct openings are attachments", async ({ada}) => {
    await ada.goto("/tidewater");

    const hostileLink = ada.getByRole("link", {name: /Hostile files/});

    await expect(hostileLink).toBeVisible();
    await hostileLink.click();
    await expect(ada).toHaveURL(/\/tidewater\/plugin-pages\/[^/]+\/hostile$/);

    const frame = ada.locator("iframe[title='Hostile files']");

    await expect(frame).toHaveAttribute("sandbox", "allow-scripts");

    const source = await frame.getAttribute("src");
    const match = source?.match(/^\/extensions\/([0-9a-f]{64})\//);

    expect(match, String(source)).not.toBeNull();

    const digest = match![1]!;

    const htmlResponse = await ada.request.get(new URL(source!, ada.url()).toString());
    const headers = htmlResponse.headers();

    expect(headers["content-security-policy"]).toContain("sandbox allow-scripts");
    expect(headers["x-content-type-options"]).toBe("nosniff");
    expect(headers["connection-allowlist"]).toContain("webrtc=block");
    expect(headers["connection-allowlist"]).toContain("redirects=block");
    expect(headers["x-dns-prefetch-control"]).toBe("off");
    expect(headers["cross-origin-opener-policy"]).toBe("same-origin");
    expect(headers["cross-origin-resource-policy"]).toBe("cross-origin");

    for (const name of ["attack.svg", "attack.xml", "attack.xhtml"]) {
        const response = await ada.request.get(
            new URL(`/extensions/${digest}/files/${name}`, ada.url()).toString(),
            {headers: {"Sec-Fetch-Dest": "document"}},
        );

        const fileHeaders = response.headers();

        expect(fileHeaders["content-disposition"], name).toMatch(/^attachment/);
        expect(fileHeaders["content-security-policy"], name).toContain("sandbox allow-scripts");
        expect(fileHeaders["x-content-type-options"], name).toBe("nosniff");
    }

    const downloadPromise = ada.waitForEvent("download");
    const attackURL = new URL(`/extensions/${digest}/files/attack.html`, ada.url()).toString();

    await ada.goto(attackURL).catch(() => undefined);

    const download = await downloadPromise;

    expect(download.suggestedFilename()).toBe("attack.html");
    await expect(ada).toHaveURL(/\/tidewater\/plugin-pages\/[^/]+\/hostile$/);
    await expect(ada.getByRole("heading", {level: 1, name: "Hostile files"})).toBeVisible();
    expect(ada.frames().some(candidate => candidate.url().includes("/files/attack.svg"))).toBe(false);
});
