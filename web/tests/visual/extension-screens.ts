import {expect, type Page} from "@playwright/test";

import * as ext from "./extension-fixtures";
import * as plugin from "./plugin-fixtures";
import type {Screen} from "./screen";
import type {Overrides} from "./serve";

const base = "/tidewater";
const extensions = `${base}/settings/extensions`;

const PACKAGES: Overrides = {"extensions/packages": {items: ext.EXTENSION_PACKAGES}};
const THEMES: Overrides = {"extensions/themes": {items: ext.EXTENSION_THEMES}};
const KEYS: Overrides = {"extensions/publisher-keys": {items: ext.EXTENSION_KEYS}};

async function chooseArchive(page: Page): Promise<void> {
    await page.getByRole("button", {name: "Install package"}).first().click();

    await page.getByLabel("Choose a package archive").setInputFiles({
        name: "backup-watch-0.4.0.vrpkg",
        mimeType: "application/octet-stream",
        buffer: Buffer.from("PK\u0003\u0004example"),
    });
}

export const EXTENSION_SCREENS: readonly Screen[] = [
    {
        name: "plugins",
        path: `${base}/extensions`,
        overrides: {
            "extensions/state": plugin.EXTENSION_STATE_ENABLED,
            "extensions/activations": plugin.activationPage([plugin.activation()]),
        },
        act: page => expect(page.getByRole("heading", {name: "Available plugins"})).toBeVisible(),
    },
    {
        name: "extensions-packages",
        path: `${extensions}?show=packages`,
        overrides: PACKAGES,
        act: async (page: Page): Promise<void> => {
            await expect(page.getByRole("heading", {name: "Installed packages"})).toBeVisible();
            await expect(page.getByText("Signed by a trusted key").first()).toBeVisible();
        },
    },
    {
        name: "extensions-packages-empty",
        path: `${extensions}?show=packages`,
        overrides: {"extensions/packages": {items: []}},
        act: page => expect(page.getByText("No packages are installed")).toBeVisible(),
    },
    {
        name: "extensions-install-review",
        path: `${extensions}?show=packages`,
        overrides: {
            ...PACKAGES,
            "POST extensions/packages/inspect": ext.EXTENSION_INSPECTION,
        },
        act: async (page: Page): Promise<void> => {
            await chooseArchive(page);
            await expect(page.getByRole("heading", {name: "Review the package"})).toBeVisible();
            await expect(page.getByText("What it asks for")).toBeVisible();
            await page.getByText("Sensitive").first().scrollIntoViewIfNeeded();
        },
    },
    {
        name: "extensions-install-confirm",
        path: `${extensions}?show=packages`,
        overrides: {
            ...PACKAGES,
            "POST extensions/packages/inspect": ext.EXTENSION_INSPECTION,
        },
        act: async (page: Page): Promise<void> => {
            await chooseArchive(page);
            await expect(page.getByRole("heading", {name: "Review the package"})).toBeVisible();
            await page.getByRole("button", {name: "Continue to confirmation"}).click();
            await expect(page.getByRole("heading", {name: "Confirm installation"})).toBeVisible();
            await page.getByLabel(/I understand this package is unsigned/).check();
            await expect(page.getByRole("button", {name: "Install package"}).last()).toBeEnabled();
        },
    },
    {
        name: "extensions-install-blocked",
        path: `${extensions}?show=packages`,
        overrides: {
            ...PACKAGES,
            "POST extensions/packages/inspect": ext.EXTENSION_INSPECTION_BLOCKED,
        },
        act: async (page: Page): Promise<void> => {
            await chooseArchive(page);
            await expect(page.getByText("This package cannot be installed")).toBeVisible();
        },
    },
    {
        name: "extensions-remove-dependants",
        path: `${extensions}?show=packages`,
        overrides: PACKAGES,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Actions for acme/shared 1.0.0"}).click();
            await page.getByRole("menuitem", {name: "Remove version…"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog.getByText("Other installed packages depend on this package")).toBeVisible();
            await expect(dialog.getByText("acme/server-status 1.2.0 needs ^1.0.0")).toBeVisible();
        },
    },
    {
        name: "extensions-themes",
        path: `${extensions}?show=themes`,
        overrides: THEMES,
        act: async (page: Page): Promise<void> => {
            await expect(page.getByRole("heading", {name: "Themes"})).toBeVisible();
            await expect(page.getByRole("listitem", {name: "Aurora 1.2.0"}).getByText("Active")).toBeVisible();
        },
    },
    {
        name: "extensions-themes-preview",
        path: `${extensions}?show=themes`,
        overrides: {
            ...THEMES,
            "extensions/theme/active": ext.EXTENSION_ACTIVE_THEME,
        },
        act: async (page: Page): Promise<void> => {
            const card = page.getByRole("listitem", {name: "Ember 2.0.1"});

            await card.getByRole("button", {name: "Try it"}).click();
            await expect(page.locator("[data-theme-preview=true]")).toContainText("Trying Ember.");

            await expect(page.locator("[data-theme-preview=true]")
                .getByRole("button", {name: "Keep theme"})).toBeVisible();

            await card.getByText("Trying").scrollIntoViewIfNeeded();
        },
    },
    {
        name: "extensions-theme-editor",
        path: `${extensions}?show=editor`,
        overrides: {
            ...THEMES,
            "POST extensions/themes/validate": ext.EXTENSION_VALIDATION_OK,
        },
        act: async (page: Page): Promise<void> => {
            await expect(page.getByRole("heading", {name: "Theme editor"})).toBeVisible();
            await expect(page.getByText("Stylesheet accepted by the server. The live preview uses it.")).toBeVisible();
            await expect(page.getByText("All checks pass").first()).toBeVisible();
        },
    },
    {
        name: "extensions-theme-editor-defaults",
        path: `${extensions}?show=editor`,
        overrides: {
            "extensions/themes": {items: []},
            "POST extensions/themes/validate": ext.EXTENSION_VALIDATION_OK,
        },
        act: async (page: Page): Promise<void> => {
            await expect(page.getByRole("heading", {name: "Theme editor"})).toBeVisible();
            await expect(page.locator("#light-ground")).toHaveValue("oklch(0.975 0 0)");
            await expect(page.locator("#dark-ground")).toHaveValue("oklch(0.115 0.002 250)");
            await expect(page.locator("#dark-sheet")).toHaveValue("oklch(0.132 0.002 250)");
        },
    },
    {
        name: "extensions-theme-editor-invalid",
        path: `${extensions}?show=editor`,
        overrides: {
            ...THEMES,
            "POST extensions/themes/validate": ext.EXTENSION_VALIDATION_BAD,
        },
        act: async (page: Page): Promise<void> => {
            await expect(page.getByText("The server refused this stylesheet")).toBeVisible();
            await expect(page.getByText("Line 2")).toBeVisible();
            await page.getByText("Line 2").scrollIntoViewIfNeeded();
        },
    },
    {
        name: "extensions-keys",
        path: `${extensions}?show=keys`,
        overrides: KEYS,
        act: async (page: Page): Promise<void> => {
            await expect(page.getByRole("heading", {name: "Publisher keys"})).toBeVisible();
            await expect(page.getByText("Acme release signing key")).toBeVisible();
        },
    },
    {
        name: "extensions-keys-add",
        path: `${extensions}?show=keys`,
        overrides: KEYS,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Trust a key"}).first().click();

            const dialog = page.getByRole("dialog");

            await expect(dialog.getByLabel("Publisher", {exact: true})).toBeVisible();
            await dialog.getByLabel("Publisher", {exact: true}).fill("acme");
            await dialog.getByLabel("Public key").fill("MCowBQYDK2VwAyEAexample");
        },
    },
    {
        name: "extensions-settings",
        path: `${extensions}?show=settings`,
        overrides: {"extensions/state": ext.EXTENSION_STATE},
        act: async (page: Page): Promise<void> => {
            await expect(page.getByRole("switch", {name: "Extensions are enabled"}))
                .toHaveAttribute("aria-checked", "true");

            await expect(page.getByRole("switch", {name: "Require signed packages"}))
                .toHaveAttribute("aria-checked", "false");
        },
    },
    {
        name: "extensions-settings-disabled",
        path: `${extensions}?show=settings`,
        overrides: {"extensions/state": ext.EXTENSION_STATE_DISABLED},
        act: page => expect(page.getByText("Extensions are switched off for this installation.")).toBeVisible(),
    },
    {
        name: "safe-mode-sign-in",
        path: "/sign-in?safe-mode=1",
        overrides: {"extensions/theme/active": ext.EXTENSION_ACTIVE_THEME},
        act: page => expect(page.getByRole("complementary", {name: "Safe mode"})).toBeVisible(),
    },
    {
        name: "safe-mode-overview",
        path: `${base}?safe-mode=1`,
        overrides: {
            "extensions/theme/active": ext.EXTENSION_ACTIVE_THEME,
            ...THEMES,
        },
        act: async (page: Page): Promise<void> => {
            await expect(page.getByRole("complementary", {name: "Safe mode"})).toBeVisible();
            await expect(page.getByRole("link", {name: "Extension settings"})).toBeVisible();
        },
    },
];
