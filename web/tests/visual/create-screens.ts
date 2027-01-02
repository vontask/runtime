import {expect, type Page} from "@playwright/test";

import * as data from "./fixtures";
import {principal, uuid} from "./fixtures";
import {FLEET} from "./fleet-fixtures";
import type {Screen} from "./screen";

const START = "/tidewater/instances/new";
const ARENA = uuid("fleet/arena");

/** An application that nobody has given instances yet. */
const UNPLACED = {...FLEET, targets: {items: []}};

/** The count is saved, and no release has been deployed. */
const WAITING = {
    targets: {items: data.targets.slice(0, 1).map(({activeReleaseId: _, ...target}) => ({...target, replicas: 1}))},
};

/** Every step that leads from an application or a template to a running instance. */
export const CREATE_SCREENS: readonly Screen[] = [
    {
        name: "create-start",
        path: START,
        overrides: FLEET,
        act: (page: Page): Promise<void> =>
            expect(page.getByRole("list", {name: "Applications"}).getByRole("link")).not.toHaveCount(0),
    },
    {
        name: "create-templates",
        path: START,
        overrides: FLEET,
        act: async (page: Page): Promise<void> => {
            await page.getByText("Something new").click();
            await page.getByRole("list", {name: "Templates"}).getByRole("link").first().click();
            await expect(page).toHaveURL(/apply\?.*show=instance/);
            await page.goBack();
            await page.getByText("Something new").click();
            await expect(page.getByRole("link", {name: "Import an Egg"})).toBeVisible();
        },
    },
    {
        name: "create-more",
        path: `${START}?scope=${ARENA}&env=production`,
        overrides: FLEET,
        act: async (page: Page): Promise<void> => {
            await page.getByLabel("Instances to add").fill("2");
            await expect(page.getByRole("button", {name: "Add 2 instances"})).toBeEnabled();
        },
    },
    {
        name: "create-first",
        path: `${START}?scope=${ARENA}&env=production`,
        overrides: UNPLACED,
        act: async (page: Page): Promise<void> => {
            await page.getByText("Only some machines").click();
            await page.getByLabel("region=syd").check();
            await expect(page.getByText(/places each instance where there is room/)).toContainText("syd-04");
        },
    },
    {
        name: "create-nowhere",
        path: `${START}?scope=${ARENA}&env=production`,
        overrides: UNPLACED,
        act: async (page: Page): Promise<void> => {
            await page.getByText("Only some machines").click();
            await page.getByLabel("region=per").check();
            await expect(page.getByText(/No machine can take an instance/)).toBeVisible();
        },
    },
    {
        name: "create-saved",
        path: `${START}?scope=${uuid("northreach")}&env=production`,
        overrides: {
            [`PUT applications/${uuid("northreach")}/targets/${data.environments[0]!.id}`]: data.targets[0],
        },
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Add 1 instance"}).click();
            await expect(page.getByText("The new instances are starting")).toBeVisible();
        },
    },
    {
        name: "create-publish",
        path: `${START}?scope=${uuid("northreach")}&env=production&item=${uuid("draft")}&show=placed`,
        overrides: WAITING,
        act: (page: Page): Promise<void> => expect(page.getByRole("link", {name: "Review and publish"})).toBeVisible(),
    },
    {
        name: "create-denied",
        path: START,
        overrides: {me: principal(["instance.read", "config.read"])},
        act: (page: Page): Promise<void> => expect(page.getByText("You cannot add instances")).toBeVisible(),
    },
    {
        name: "create-empty",
        path: "/tidewater/instances",
        overrides: {instances: {items: []}},
        act: (page: Page): Promise<void> => expect(page.getByRole("link", {name: "New instance"})).toBeVisible(),
    },
];
