import {expect, type Page} from "@playwright/test";

import type {Schema} from "../../src/api/client";

import {ago, uuid} from "./fixtures";
import type {Screen} from "./screen";

const panel = "/tidewater/settings/recovery";

const author = {kind: "system", name: "Runtime"} as const;

const succeeded: Schema<"RecoveryRun"> = {
    id: uuid("recovery/first"),
    backupId: uuid("recovery/first/backup"),
    destination: "local",
    cause: "schedule",
    state: "succeeded",
    version: "0.5.0",
    totalBytes: 2_400_000_000,
    sentBytes: 38_000_000,
    assets: 214,
    sentAssets: 3,
    repairedAssets: 0,
    author,
    createdAt: ago(60 * 24 * 2),
    finishedAt: ago(60 * 24 * 2 - 4),
};

const failed: Schema<"RecoveryRun"> = {
    id: uuid("recovery/second"),
    destination: "s3",
    cause: "schedule",
    state: "failed",
    code: "destination_unavailable",
    message: "The destination could not be reached or refused a request.",
    author,
    createdAt: ago(60 * 24 * 2),
    finishedAt: ago(60 * 24 * 2 - 1),
};

const overview: Schema<"RecoveryOverview"> = {
    settings: {
        revision: 2,
        mode: "managed",
        schedule: "0 3 * * 0",
        timeZone: "Australia/Sydney",
        keep: 3,
        overdueHours: 192,
        nextRunAt: ago(-60 * 24 * 5),
    },
    recipients: ["age1examplepublicrecoverykeyexamplepublicrecoverykeyexamplepub"],
    signer: "4f9c".repeat(16),
    destinations: [
        {name: "local", location: "/var/lib/runtime/recovery", lastSuccessAt: ago(60 * 24 * 2), lastRun: succeeded},
        {name: "s3", location: "https://s3.example.com runtime-recovery", lastRun: failed},
    ],
    overdue: false,
    notices: [{code: "backup_failed", message: "The last backup to at least one destination failed."}],
};

export const RECOVERY_ENDPOINTS: Readonly<Record<string, unknown>> = {
    recovery: overview,
    "recovery/backups": {items: [failed, succeeded]},
};

export const RECOVERY_SCREENS: readonly Screen[] = [
    {
        name: "recovery",
        path: panel,
        act: page => expect(page.getByRole("button", {name: "Back up now"})).toBeVisible(),
    },
    {
        name: "recovery-settings",
        path: panel,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Change settings"}).click();
            await expect(page.getByRole("dialog").getByLabel("Backups to keep")).toHaveValue("3");
        },
    },
    {
        name: "recovery-unconfigured",
        path: panel,
        overrides: {
            "recovery/backups": {items: []},
            recovery: {
                settings: {...overview.settings, mode: "disabled"},
                recipients: [],
                destinations: [],
                overdue: false,
                notices: [{
                    code: "backups_disabled",
                    message: "Nothing backs up Runtime, or watches whether another tool does.",
                }],
            } satisfies Schema<"RecoveryOverview">,
        },
        act: page => expect(page.getByText("The server has no destination.")).toBeVisible(),
    },
];
