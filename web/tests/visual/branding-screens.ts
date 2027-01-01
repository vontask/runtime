import {expect, type Page} from "@playwright/test";

import {CUSTOM_BRANDING} from "./branding-fixtures";
import type {Screen} from "./screen";

const base = "/tidewater";

export const BRANDING_SCREENS: readonly Screen[] = [
    {
        name: "branding",
        path: `${base}/settings/branding`,
        overrides: {branding: CUSTOM_BRANDING},
        act: async (page: Page): Promise<void> => {
            await expect(page.getByRole("img", {name: /Preview of the application shell/})).toHaveCount(2);
            await expect(page.getByLabel("Pick the light accent colour")).toBeVisible();
            await expect(page.getByText("Button text").first()).toBeVisible();
            await expect(page.getByText("Link contrast").first()).toBeVisible();
        },
    },
];
