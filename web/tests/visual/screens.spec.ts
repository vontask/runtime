import AxeBuilder from "@axe-core/playwright";
import {expect, test, type Page} from "@playwright/test";

import {changes, preview, principal, uuid} from "./fixtures";
import {refuse, serve, type Overrides} from "./serve";

const OUTPUT = "../.data/screenshots";

const SIZES = {desktop: {width: 1440, height: 900}, phone: {width: 390, height: 844}} as const;

interface Screen {
    readonly name: string;
    readonly path: string;
    readonly overrides?: Overrides;
    readonly working?: boolean;
    readonly act?: (page: Page, size: keyof typeof SIZES) => Promise<void>;
}

const EMPTY = {items: []};
const north = uuid("northreach");
const base = "/tidewater";

const FRESH: Overrides = {
    "": {
        id: uuid("workspace"),
        slug: "tidewater",
        name: "Tidewater",
        rootScopeId: uuid("root"),
        revision: 0,
        createdAt: "2026-11-30T04:00:00Z",
    },
    scopes: {
        items: [{
            id: uuid("root"),
            kind: "root",
            slug: "root",
            name: "Tidewater",
            path: "/",
            createdAt: "2026-11-30T04:00:00Z",
        }],
    },
    environments: EMPTY,
    agents: EMPTY,
    enrolments: EMPTY,
    instances: EMPTY,
    targets: EMPTY,
    deployments: EMPTY,
    drafts: EMPTY,
    capacity: {agents: [], unsatisfied: []},
};

const SCREENS: readonly Screen[] = [
    {name: "setup", path: "/setup", overrides: {setup: {required: true}}},
    {name: "sign-in", path: "/sign-in"},
    {
        name: "sign-in-refused",
        path: "/sign-in",
        overrides: {"POST sessions": refuse(401, "invalid_credentials", "The email address or password is wrong.")},
        act: async page => {
            await page.getByLabel("Email address").fill("mira@tidewater.example");
            await page.getByLabel("Password").fill("not the password");
            await page.getByRole("button", {name: "Sign in"}).click();
            await expect(page.getByRole("alert")).toBeVisible();
        },
    },
    {name: "welcome", path: "/", overrides: {me: {...principal(), workspaces: []}}},
    {name: "overview", path: base},
    {name: "overview-production", path: `${base}?env=production`},
    {name: "overview-fresh", path: base, overrides: FRESH},
    {
        name: "overview-unreachable",
        path: base,
        overrides: {instances: refuse(503, "unreachable", "The server is stopping.")},
    },
    {name: "no-access", path: base, overrides: {scopes: EMPTY}},
    {name: "group", path: `${base}/scopes/${uuid("games")}/state`},
    {name: "application", path: `${base}/scopes/${north}/state`},
    {name: "application-production", path: `${base}/scopes/${north}/state?env=production`},
    {name: "configuration", path: `${base}/scopes/${north}/configuration?env=production`},
    {name: "configuration-all", path: `${base}/scopes/${north}/configuration`},
    {
        name: "configuration-file",
        path: `${base}/scopes/${north}/configuration?env=production&item=file:config/server.yaml`,
        working: true,
    },
    {name: "configuration-group", path: `${base}/scopes/${uuid("survival")}/configuration`},
    {name: "releases", path: `${base}/scopes/${north}/releases?env=production`},
    {name: "release", path: `${base}/releases/${uuid("release/north/production/48")}`},
    {
        name: "deploy",
        path: `${base}/scopes/${north}/state?env=production`,
        act: async page => {
            await page.getByRole("button", {name: "Deploy to Production"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {name: "changes", path: `${base}/changes`, working: true},
    {name: "draft", path: `${base}/drafts/${uuid("draft")}`, working: true},
    {name: "revision", path: `${base}/revisions/48`},
    {name: "deployments", path: `${base}/deployments`},
    {name: "deployment", path: `${base}/deployments/${uuid("deployment/north")}`},
    {name: "deployment-failed", path: `${base}/deployments/${uuid("deployment/arena")}`},
    {name: "operation", path: `${base}/operations/${uuid("operation/2")}`},
    {name: "instances", path: `${base}/instances`},
    {name: "agents", path: `${base}/agents`},
    {name: "agents-empty", path: `${base}/agents`, overrides: FRESH},
    {
        name: "agent-enrolment",
        path: `${base}/agents`,
        overrides: {
            "POST enrolments": {
                enrolment: {
                    id: uuid("enrolment"),
                    createdAt: "2026-11-30T04:20:00Z",
                    expiresAt: "2026-11-30T05:20:00Z",
                },
                token: "rte_EXAMPLE_ONLY_9f2c",
            },
        },
        act: async page => {
            await page.getByRole("button", {name: "Enrol an agent"}).click();
            await page.getByRole("button", {name: "Create token"}).click();
            await expect(page.getByText("Run this on the machine")).toBeVisible();
        },
    },
    {name: "agent", path: `${base}/agents/${uuid("syd-02")}`},
    {name: "secrets", path: `${base}/secrets`},
    {
        name: "secret",
        path: `${base}/secrets`,
        act: async page => {
            await page.getByRole("button", {name: "northreach-database"}).click();
            await expect(page.getByRole("dialog").getByText("v3")).toBeVisible();
        },
    },
    {name: "activity", path: `${base}/activity`},
    {
        name: "activity-forbidden",
        path: `${base}/activity`,
        overrides: {audit: refuse(403, "forbidden", "Not allowed.")},
    },
    {name: "environments", path: `${base}/settings/environments`},
    {name: "members", path: `${base}/settings/members`},
    {name: "tokens", path: `${base}/settings/tokens`},
    {name: "workspace", path: `${base}/settings/workspace`},
    {name: "account", path: `${base}/settings/account`},
    {
        name: "edit-patch",
        path: `${base}/scopes/${north}/configuration?env=production&item=file:config/server.yaml`,
        working: true,
        act: async page => {
            await page.getByRole("button", {name: "Edit"}).first().click();
            await expect(page.getByRole("button", {name: "Add to draft"}).first()).toBeVisible();
        },
    },
    {
        name: "edit-file",
        path: `${base}/scopes/${uuid("survival")}/configuration?item=file:config/server.yaml`,
        act: async page => {
            await page.getByRole("button", {name: "Edit"}).first().click();
            await expect(page.locator(".cm-content")).toBeVisible();
        },
    },
    {
        name: "edit-variable",
        path: `${base}/scopes/${north}/configuration?env=production&item=variable:DATABASE_PASSWORD`,
        act: async page => {
            await page.getByRole("button", {name: "Edit"}).first().click();
            await expect(page.getByRole("button", {name: "Add to draft"}).first()).toBeVisible();
        },
    },
    {
        name: "draft-conflict",
        path: `${base}/drafts/${uuid("draft")}`,
        overrides: {
            [`drafts/${uuid("draft")}/preview`]: {
                ...preview,
                conflicts: [{
                    changeId: changes[0]!.id,
                    entryId: changes[0]!.entryId,
                    path: "config/server.yaml",
                    revision: 49,
                }],
                violations: [{
                    introduced: true,
                    code: "secret_missing",
                    message: "The variable SESSION_KEY refers to a secret that does not exist.",
                    applicationId: north,
                    environmentId: uuid("production"),
                }],
            },
        },
    },
    {
        name: "target",
        path: `${base}/scopes/${north}/state?env=production`,
        act: async page => {
            await page.getByRole("button", {name: "Change", exact: true}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "secret-new",
        path: `${base}/secrets`,
        act: async page => {
            await page.getByRole("button", {name: "New secret"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "navigation",
        path: base,
        act: async (page, size) => {
            if (size === "phone") {
                await page.getByRole("button", {name: "Open navigation"}).click();
                await expect(page.getByRole("dialog")).toBeVisible();
            } else {
                await page.getByRole("button", {name: "Switch workspace"}).click();
                await expect(page.getByRole("menu")).toBeVisible();
            }
        },
    },
    {
        name: "palette",
        path: base,
        act: async page => {
            await page.keyboard.press("Control+k");
            await page.keyboard.type("nor");
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
];

for (const [size, viewport] of Object.entries(SIZES) as [keyof typeof SIZES, typeof SIZES.desktop][]) {
    for (const theme of ["light", "dark"] as const) {
        test.describe(`${size} ${theme}`, () => {
            test.use({viewport, colorScheme: theme, hasTouch: size === "phone"});

            for (const screen of SCREENS) {
                test(screen.name, async ({page}) => {
                    const problems: string[] = [];

                    page.on("pageerror", error => problems.push(error.message));

                    await serve(page, screen.overrides);

                    if (screen.working === true) {
                        await page.addInitScript(
                            ([key, value]) => localStorage.setItem(key, value),
                            [`runtime.draft.${uuid("workspace")}`, uuid("draft")] as const,
                        );
                    }

                    await page.goto(screen.path);

                    await expect(page.getByRole("heading", {level: 1}).or(page.getByRole("alert"))
                        .or(page.getByText("You have no access")).first()).toBeVisible();

                    await expect(page.locator("[role=status][aria-label]")).toHaveCount(0);
                    await screen.act?.(page, size);
                    await page.evaluate(() => document.fonts.ready);
                    await page.waitForTimeout(350);

                    await page.screenshot({path: `${OUTPUT}/${size}-${theme}/${screen.name}.png`});

                    const overflow = await page.evaluate(() =>
                        document.documentElement.scrollWidth - document.documentElement.clientWidth);

                    const {violations} = await new AxeBuilder({page})
                        .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
                        .analyze();

                    expect.soft(overflow, "horizontal overflow").toBeLessThanOrEqual(0);

                    const faults: readonly string[] = violations.flatMap(({id, nodes}) => nodes.slice(0, 4)
                        .map(node => `${id}: ${String(node.target[0])} ${node.any[0]?.message ?? ""}`));

                    expect.soft(faults).toEqual([]);

                    expect(problems).toEqual([]);
                });
            }
        });
    }
}
