import {expect, type Page} from "@playwright/test";

import {principal, uuid} from "./fixtures";
import * as loop from "./loop-fixtures";
import {BROKEN, LOOPED} from "./loop-fixtures";
import type {Screen} from "./screen";
import {refuse, type Overrides} from "./serve";

const EMPTY = {items: []};
const base = "/tidewater";
const north = uuid("northreach");

const ENTRIES: Overrides = {...LOOPED, [`scopes/${north}/entries`]: {items: [loop.ownEntry]}};

/** Somebody who may look at everything except the content of files, and decide about nothing. */
const READING: Overrides = {
    ...LOOPED,
    me: principal(["config.read", "instance.read", "release.read"]),
    [`loop/changes/${loop.edited.id}`]: {...loop.edited, detail: undefined},
};

const QUIET: Overrides = {
    ...LOOPED,
    "loop/changes": EMPTY,
    "loop/targets": EMPTY,
    "discovery/files": EMPTY,
    "discovery/inventories": EMPTY,
};

const DECIDED: Overrides = {
    ...LOOPED,
    "loop/decisions": {
        items: [
            {changeId: loop.edited.id, accepted: true, state: "published", revision: 49},
            {
                changeId: loop.overtaken.id,
                accepted: false,
                code: "change_closed",
                message: "A file changed again in the meantime. Look at the newer change.",
            },
        ],
    },
};

function changePath(change: {readonly id: string}): string {
    return `${base}/loop/changes/${change.id}`;
}

async function mark(page: Page, ...names: readonly string[]): Promise<void> {
    for (const name of names) {
        await page.getByRole("checkbox", {name}).check({force: true});
    }
}

/** Everything else is there, while the lists themselves never answer. */
const SLOW: Overrides = {
    ...LOOPED,
    ...Object.fromEntries(
        ["loop/changes", "loop/targets", `loop/changes/${loop.edited.id}`, "discovery/files", "discovery/inventories"]
            .map(path => [path, () => new Promise(() => {})]),
    ),
};

/** Every screen of live changes and discovery, in the states that they can be in. */
export const LOOP_SCREENS: readonly Screen[] = [
    {name: "loop-unused", path: `${base}/loop`},
    {name: "loop-changes", path: `${base}/loop`, overrides: LOOPED},
    {name: "loop-changes-loading", path: `${base}/loop`, overrides: SLOW, loading: true},
    {name: "loop-applications-loading", path: `${base}/loop/applications`, overrides: SLOW, loading: true},
    {name: "loop-change-loading", path: changePath(loop.edited), overrides: SLOW, loading: true},
    {name: "discovery-files-loading", path: `${base}/loop/files`, overrides: SLOW, loading: true},
    {name: "discovery-searches-loading", path: `${base}/loop/searches`, overrides: SLOW, loading: true},
    {name: "loop-changes-all", path: `${base}/loop?state=all`, overrides: LOOPED},
    {name: "loop-changes-empty", path: `${base}/loop`, overrides: QUIET},
    {name: "loop-changes-failed", path: `${base}/loop`, overrides: BROKEN},
    {name: "loop-changes-reading", path: `${base}/loop`, overrides: READING},
    {
        name: "loop-changes-denied",
        path: `${base}/loop`,
        overrides: {
            ...LOOPED,
            "loop/changes": refuse(403, "forbidden", "Your roles do not allow this."),
            "loop/targets": refuse(403, "forbidden", "Your roles do not allow this."),
        },
    },
    {
        name: "loop-changes-chosen",
        path: `${base}/loop`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await mark(page, "config/server.yaml on northreach-production-1", "southmere-production-1");
        },
    },
    {
        name: "loop-decision",
        path: changePath(loop.overtaken),
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Publish to configuration"}).first().click();
            await page.getByLabel("Reason").fill("The shorter interval was agreed on after the crash on Friday.");
        },
    },
    {
        name: "loop-decision-results",
        path: `${base}/loop`,
        overrides: DECIDED,
        act: async (page: Page): Promise<void> => {
            await mark(page, "config/server.yaml on northreach-production-1", "southmere-production-1");
            await page.getByRole("button", {name: "Publish to configuration"}).first().click();
            await page.getByLabel("Reason").fill("Agreed with the operators.");
            await page.getByRole("dialog").getByRole("button", {name: /^Publish/}).click();
            await expect(page.getByText("Look at the newer change.")).toBeVisible();
        },
    },
    {name: "loop-applications", path: `${base}/loop/applications`, overrides: LOOPED},
    {name: "loop-applications-failed", path: `${base}/loop/applications`, overrides: BROKEN},
    {name: "loop-applications-suspended", path: `${base}/loop/applications?state=suspended`, overrides: LOOPED},
    {
        name: "loop-release",
        path: `${base}/loop/applications?state=suspended`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: /^Actions for/}).first().click();
            await page.getByRole("menuitem", {name: "Resume live changes"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {name: "loop-change", path: changePath(loop.edited), overrides: ENTRIES},
    {
        name: "loop-change-source",
        path: changePath(loop.edited),
        overrides: ENTRIES,
        act: async (page: Page): Promise<void> => {
            await page.getByText("Whole file").click();
        },
    },
    {name: "loop-change-unreadable", path: changePath(loop.edited), overrides: READING},
    {name: "loop-change-diverged", path: changePath(loop.diverged), overrides: LOOPED},
    {name: "loop-change-overtaken", path: changePath(loop.overtaken), overrides: LOOPED},
    {name: "loop-change-findings", path: changePath(loop.guarded), overrides: LOOPED},
    {
        name: "loop-exception",
        path: changePath(loop.guarded),
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Not a credential: notify.webhook"}).click();
            await page.getByLabel("Reason").fill("The address belongs to a public test channel.");
        },
    },
    {
        name: "loop-credential-adopt",
        path: changePath(loop.guarded),
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Store as secret: notify.webhook"}).click();
            await page.getByLabel("Reason").fill("The bridge reports to a new channel.");
        },
    },
    {
        name: "loop-credential-refused",
        path: changePath(loop.guarded),
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Store all 2 as secrets"}).click();
            await page.getByLabel("Reason").fill("The bridge moved to another database.");
            await page.getByRole("dialog").getByRole("button", {name: "Store as secret"}).click();
            await expect(page.getByText("Look at it again.")).toBeVisible();
        },
    },
    {
        name: "loop-credential-map",
        path: changePath(loop.guarded),
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Use existing secret: database.password"}).click();
            await page.getByLabel("Secret", {exact: true}).selectOption({index: 1});
            await page.getByLabel("Reason").fill("The bridge shares the database of the application.");
        },
    },
    {
        name: "loop-credential-rotate",
        path: changePath(loop.secretive),
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Update the secret: auth.signing-key"}).click();
            await page.getByRole("checkbox", {name: /all of these places/}).check({force: true});
            await page.getByLabel("Reason").fill("The key was replaced after the audit.");
        },
    },
    {name: "loop-change-binary", path: changePath(loop.rebuilt), overrides: LOOPED},
    {name: "loop-change-binary-failed", path: changePath(loop.failing), overrides: LOOPED},
    {name: "loop-change-replacement", path: changePath(loop.upgraded), overrides: LOOPED},
    {name: "loop-change-withheld", path: changePath(loop.secretive), overrides: LOOPED},
    {
        name: "loop-change-missing",
        path: changePath(loop.edited),
        overrides: {
            ...LOOPED,
            [`loop/changes/${loop.edited.id}`]: refuse(404, "not_found", "The change does not exist."),
        },
    },
    {name: "loop-application", path: `${base}/scopes/${north}/loop?env=production`, overrides: LOOPED},
    {name: "loop-application-state", path: `${base}/scopes/${north}/loop?env=production&show=state`, overrides: LOOPED},
    {name: "loop-application-live", path: `${base}/scopes/${north}/state?env=production`, overrides: LOOPED},
    {name: "loop-group", path: `${base}/scopes/${uuid("games")}/loop`, overrides: LOOPED},
    {name: "loop-instance", path: `${base}/instances/${loop.edited.instanceId}`, overrides: LOOPED},
    {name: "loop-instance-changes", path: `${base}/instances/${loop.edited.instanceId}/loop`, overrides: LOOPED},
    {name: "discovery-files", path: `${base}/loop/files`, overrides: LOOPED},
    {name: "discovery-files-empty", path: `${base}/loop/files`, overrides: QUIET},
    {name: "discovery-files-failed", path: `${base}/loop/files`, overrides: BROKEN},
    {
        name: "discovery-preview",
        path: `${base}/loop/files`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "plugins/kits/starter.yaml", exact: true}).click();
            await expect(page.getByText("cooldown-minutes")).toBeVisible();
        },
    },
    {
        name: "discovery-preview-findings",
        path: `${base}/loop/files`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "plugins/bridge/config.yaml", exact: true}).click();
            await expect(page.getByText("database.password", {exact: true})).toBeVisible();
        },
    },
    {
        name: "discovery-preview-withheld",
        path: `${base}/loop/files`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "plugins/bridge/id_ed25519", exact: true}).click();
        },
    },
    {
        name: "discovery-preview-held",
        path: `${base}/loop/files?state=held`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: loop.heldFile.path, exact: true}).click();
        },
    },
    {
        name: "discovery-import",
        path: `${base}/loop/files`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await mark(page, "plugins/kits/starter.yaml", "plugins/bridge/config.yaml");
            await page.getByRole("button", {name: "Import", exact: true}).click();
            await page.getByRole("dialog").getByRole("combobox").first().selectOption({index: 1});
        },
    },
    {
        name: "discovery-import-uploading",
        path: `${base}/loop/files`,
        overrides: {
            ...LOOPED,
            "discovery/imports": {items: [{fileId: loop.binaryFile.id, accepted: false, code: "needs_upload"}]},
        },
        act: async (page: Page): Promise<void> => {
            await mark(page, "plugins/portals.jar");
            await page.getByRole("button", {name: "Import", exact: true}).click();
            await page.getByRole("dialog").getByRole("button", {name: "Add to draft"}).click();
            await expect(page.getByText("1 file uploading first")).toBeVisible();
        },
    },
    {
        name: "discovery-import-refused",
        path: `${base}/loop/files`,
        overrides: {
            ...LOOPED,
            "discovery/imports": {
                draftId: uuid("draft"),
                items: [
                    {fileId: loop.plainFile.id, accepted: true, otherApplications: 2},
                    {
                        fileId: loop.bridgeFile.id,
                        accepted: false,
                        code: "credentials_detected",
                        findings: loop.bridgeContent.findings,
                    },
                ],
            },
        },
        act: async (page: Page): Promise<void> => {
            await mark(page, "plugins/kits/starter.yaml", "plugins/bridge/config.yaml");
            await page.getByRole("button", {name: "Import", exact: true}).click();
            await page.getByRole("dialog").getByRole("combobox").first().selectOption({index: 1});
            await page.getByRole("dialog").getByRole("button", {name: "Add to draft"}).click();
            await expect(page.getByText("The file seems to hold credentials.")).toBeVisible();
        },
    },
    {
        name: "discovery-dismiss",
        path: `${base}/loop/files`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await mark(page, "plugins/kits/starter.yaml");
            await page.getByRole("button", {name: "Dismiss", exact: true}).click();
        },
    },
    {name: "discovery-searches", path: `${base}/loop/searches`, overrides: LOOPED},
    {name: "discovery-searches-empty", path: `${base}/loop/searches`, overrides: QUIET},
    {name: "policy-loop-new", path: `${base}/policies/new`, overrides: LOOPED},
    {name: "policy-loop-edit", path: `${base}/policies/${uuid("policy/loop")}`, overrides: LOOPED},
    {
        name: "policy-loop-discovery",
        path: `${base}/policies/${uuid("policy/loop")}`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByLabel("Test a path").fill("plugins/bridge/config.yaml");
            await page.getByLabel("Test a path").scrollIntoViewIfNeeded();
        },
    },
    {
        name: "policy-loop-adoption",
        path: `${base}/policies/${uuid("policy/loop")}`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            const effect = page.getByLabel("What happens to matching files").first();

            await effect.selectOption("adopt");
            await effect.scrollIntoViewIfNeeded();
        },
    },
    {name: "policy-loop-direct", path: `${base}/policies/${uuid("policy/loop/north")}`, overrides: LOOPED},
    {name: "policy-detection-edit", path: `${base}/policies/${uuid("policy/detection")}`, overrides: LOOPED},
    {name: "policy-loop-reading", path: `${base}/policies/${uuid("policy/loop")}`, overrides: READING},
    {
        name: "policy-loop-effective",
        path: `${base}/scopes/${north}/policies?env=production`,
        overrides: LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByText("Every setting and the policy behind it").click();
            await page.getByText("Every setting and the policy behind it").scrollIntoViewIfNeeded();
        },
    },
];
