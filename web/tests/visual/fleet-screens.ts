import {expect, type Page} from "@playwright/test";

import {uuid} from "./fixtures";
import {FLEET} from "./fleet-fixtures";
import type {Screen} from "./screen";

const base = "/tidewater";

/** A workspace with about sixty instances, which is what the lists are designed for. */
export const FLEET_SCREENS: readonly Screen[] = [
    {
        name: "fleet-instances",
        path: `${base}/instances`,
        overrides: FLEET,
        // The menu is the last column, so its place shows whether the table fits the width of the window.
        act: async (page: Page): Promise<void> => {
            const menu = page.getByRole("button", {name: "Actions for arena-events-1"});

            await expect(menu).toBeVisible();

            const {left, right, width} = await menu.evaluate(element => {
                const box: DOMRect = element.getBoundingClientRect();

                return {left: box.left, right: box.right, width: window.innerWidth};
            });

            expect(left).toBeGreaterThanOrEqual(0);
            expect(right).toBeLessThanOrEqual(width);
        },
    },
    {
        name: "fleet-failed",
        path: `${base}/instances/${uuid("fleet/instance/arena-production-2")}`,
        overrides: FLEET,
        act: (page: Page): Promise<void> => expect(page.getByRole("alert")).toContainText("Exited with status 137"),
    },
    {
        name: "fleet-attention",
        path: `${base}/instances?state=attention`,
        overrides: FLEET,
    },
    {
        name: "fleet-grouped",
        path: `${base}/instances?env=production`,
        overrides: FLEET,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: "Group by"}).click();
            await page.getByRole("menuitem", {name: "Group", exact: true}).click();

            await expect(page.getByRole("rowheader", {name: /^Minigames/})
                .or(page.getByRole("columnheader", {name: /^Minigames/}))).toBeVisible();
        },
    },
    {
        name: "fleet-selected",
        path: `${base}/instances?scope=${uuid("fleet/survival")}`,
        overrides: FLEET,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("checkbox", {name: /^Select /}).nth(1).check();
            await page.getByRole("checkbox", {name: /^Select /}).nth(4).click({modifiers: ["Shift"]});
            await expect(page.getByText("4 instances selected")).toBeVisible();
        },
    },
    {
        name: "fleet-menu",
        path: `${base}/instances`,
        overrides: FLEET,
        act: async (page: Page): Promise<void> => {
            await page.getByRole("button", {name: /^Actions for/}).nth(3).click();
            await expect(page.getByRole("menuitem", {name: "Console"})).toBeVisible();
        },
    },
    {
        name: "fleet-nothing",
        path: `${base}/instances?search=tournament`,
        overrides: FLEET,
        act: (page: Page): Promise<void> => expect(page.getByRole("button", {name: "Clear filters"})).toBeVisible(),
    },
    {name: "fleet-overview", path: base, overrides: FLEET},
    {name: "fleet-monitoring", path: `${base}/monitoring`, overrides: FLEET},
];
