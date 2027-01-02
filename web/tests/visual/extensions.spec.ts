import {expect, test} from "@playwright/test";

import * as ext from "./extension-fixtures";
import {serve} from "./serve";

const CUSTOM_BRANDING = {revision: 2, accentLight: "#0055cc", accentDark: "#66aaff"};

test("loads without an active theme and without console errors", async ({page}) => {
    const errors: string[] = [];
    const failures: string[] = [];

    page.on("console", message => {
        if (message.type() === "error") {
            errors.push(message.text());
        }
    });

    page.on("pageerror", error => errors.push(error.message));

    page.on("response", response => {
        if (response.status() >= 400) {
            failures.push(`${String(response.status())} ${response.url()}`);
        }
    });

    await serve(page, {"extensions/activations": {items: []}});

    const activeResponse = page.waitForResponse(response => response.url().includes("/api/v1/extensions/theme/active"));

    await page.goto("/tidewater");
    expect((await activeResponse).status()).toBe(204);
    await expect(page.getByRole("heading", {level: 1})).toBeVisible();
    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(0);
    await expect(page.locator("#runtime-theme-stylesheet")).toHaveCount(0);

    const dashboardGround: string = await page.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue("--ground").trim());

    expect(dashboardGround).not.toBe("");
    expect(dashboardGround).not.toBe("#f6f7f9");

    const signInResponse = page.waitForResponse(response => response.url().includes("/api/v1/extensions/theme/active"));

    await page.goto("/sign-in");
    expect((await signInResponse).status()).toBe(204);
    await expect(page.getByRole("heading", {level: 1})).toBeVisible();
    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(0);
    await expect(page.locator("#runtime-theme-stylesheet")).toHaveCount(0);

    expect(failures).toEqual([]);
    expect(errors).toEqual([]);
});

test("safe mode skips the active theme and survives navigation", async ({page}) => {
    const extensionRequests: string[] = [];

    page.on("request", request => {
        if (request.url().includes("/extensions/")) {
            extensionRequests.push(request.url());
        }
    });

    await serve(page, {
        branding: CUSTOM_BRANDING,
        "extensions/theme/active": ext.EXTENSION_ACTIVE_THEME,
    });

    await page.goto("/tidewater?safe-mode=1");

    await expect(page.getByRole("complementary", {name: "Safe mode"})).toBeVisible();
    await expect(page.getByRole("heading", {level: 1})).toBeVisible();
    expect(extensionRequests).toEqual([]);
    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(0);
    await expect(page.locator("#runtime-theme-stylesheet")).toHaveCount(0);

    const safeGround: string = await page.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue("--ground").trim());

    expect(safeGround).not.toBe("#f6f7f9");

    // The bar links to the extension screens, and the tab remembers safe mode without the query parameter.
    await page.getByRole("link", {name: "Extension settings"}).click();
    await expect(page.getByRole("heading", {level: 1, name: "Extension packages"})).toBeVisible();
    await expect(page.getByRole("heading", {name: "Installed packages"})).toBeVisible();
    await expect(page.getByRole("complementary", {name: "Safe mode"})).toBeVisible();
    expect(page.url()).not.toContain("safe-mode");
    expect(extensionRequests.filter(url => url.includes("/theme"))).toEqual([]);
    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(0);

    await page.getByRole("button", {name: "Leave safe mode"}).click();

    await expect(page.getByRole("complementary", {name: "Safe mode"})).toHaveCount(0);
    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(1);

    await expect(page.locator("#runtime-theme-stylesheet")).toHaveAttribute(
        "href",
        `/extensions/${ext.AURORA_DIGEST}/theme.css`,
    );

    await expect.poll(async () => page.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue("--ground").trim())).toBe("#f6f7f9");

    const colours = await page.evaluate(() => {
        const styles: CSSStyleDeclaration = getComputedStyle(document.documentElement);

        return {
            azure: styles.getPropertyValue("--azure").trim(),
            sheet: styles.getPropertyValue("--sheet").trim(),
        };
    });

    // The theme wins over product defaults, and the configured branding accent still wins over the theme.
    expect(colours.sheet).toBe("#ffffff");
    expect(colours.azure.toLowerCase()).toBe("#0055cc");
});

test("the sign-in page offers safe mode from the keyboard", async ({page}) => {
    await serve(page, {"extensions/theme/active": ext.EXTENSION_ACTIVE_THEME});
    await page.goto("/sign-in");

    const link = page.getByRole("link", {name: "Open safe mode"});

    await expect(link).toBeVisible();
    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(1);
    await link.focus();
    await expect(link).toBeFocused();
    await page.keyboard.press("Enter");

    await expect(page).toHaveURL(/safe-mode=1/);
    await expect(page.getByRole("complementary", {name: "Safe mode"})).toBeVisible();
    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(0);
    await expect(page.locator("#runtime-theme-stylesheet")).toHaveCount(0);
});

test("the keyboard shortcut enters safe mode from any page and removes the active theme", async ({page}) => {
    await serve(page, {"extensions/theme/active": ext.EXTENSION_ACTIVE_THEME});
    await page.goto("/tidewater");

    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(1);
    await page.keyboard.press("Alt+Shift+S");

    await expect(page).toHaveURL(/safe-mode=1/);
    await expect(page.getByRole("complementary", {name: "Safe mode"})).toBeVisible();
    await expect(page.locator("#runtime-theme-tokens")).toHaveCount(0);
});

test("trying a theme then ending the preview restores the installation theme", async ({page}) => {
    await serve(page, {
        "extensions/themes": {items: ext.EXTENSION_THEMES},
        "extensions/theme/active": ext.EXTENSION_ACTIVE_THEME,
    });

    await page.goto("/tidewater/settings/extensions?show=themes");

    const card = page.getByRole("listitem", {name: "Ember 2.0.1"});

    await expect(page.getByRole("listitem", {name: "Aurora 1.2.0"})).toBeVisible();

    await expect.poll(async () => page.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue("--azure").trim())).toBe("#007fff");

    await card.getByRole("button", {name: "Try it"}).click();

    const bar = page.locator("[data-theme-preview=true]");

    await expect(bar).toContainText("Trying Ember.");
    await expect(bar).toContainText("only in this browser");

    await expect.poll(async () => page.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue("--azure").trim())).toBe("#8a3b12");

    await bar.getByRole("button", {name: "End preview"}).click();
    await expect(bar).toHaveCount(0);

    await expect.poll(async () => page.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue("--azure").trim())).toBe("#007fff");
});
