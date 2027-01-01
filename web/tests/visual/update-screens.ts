import {expect, type Page} from "@playwright/test";

import type {Screen} from "./screen";
import {refuse} from "./serve";
import {activeRun, failedUpdate, stoppedUpdate, updateOverview, updatePlan} from "./update-fixtures";

const base = "/tidewater";
const panel = `${base}/settings/updates`;

export const UPDATE_SCREENS: readonly Screen[] = [
    {
        name: "updates",
        path: panel,
        act: page => expect(page.getByText("Needs version 0.4.0 or later.")).toBeVisible(),
    },
    {
        name: "updates-running",
        path: panel,
        overrides: {updates: {...updateOverview, activeRun}},
        act: page => expect(page.getByRole("link", {name: "Follow the update"})).toBeVisible(),
    },
    {
        name: "updates-preview",
        path: panel,
        overrides: {"POST updates/preview": updatePlan},
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Update", exact: true}).click();

            const dialog = page.getByRole("dialog");

            await dialog.getByLabel("Database backup").selectOption("external");
            await dialog.getByRole("button", {name: "Preview"}).click();
            await expect(dialog.getByRole("button", {name: "Start update"})).toBeDisabled();
        },
    },
    {
        name: "updates-settings",
        path: panel,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Change settings"}).click();
            await expect(page.getByRole("dialog").getByLabel("Time zone")).toHaveValue("Australia/Sydney");
        },
    },
    {
        name: "update-run-stopped",
        path: `${base}/updates/${stoppedUpdate.id}`,
        act: page => expect(page.getByRole("button", {name: "Resume"})).toBeVisible(),
    },
    {
        name: "update-run-failed",
        path: `${base}/updates/${failedUpdate.id}`,
        act: page => expect(page.getByText("docker compose up --detach server")).toBeVisible(),
    },
    {
        name: "update-run-replacing",
        path: `${base}/updates/${activeRun.id}`,
        overrides: {[`updates/runs/${activeRun.id}`]: refuse(503, "updating", "The server is updating.")},
        act: page => expect(page.getByText("expected while it is replaced")).toBeVisible(),
    },
];
