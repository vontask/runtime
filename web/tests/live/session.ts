import {expect, test as base, type Page} from "@playwright/test";

export function readSetting(name: string): string {
    const value: string | undefined = process.env[name];

    if (value === undefined || value === "") {
        throw new Error(`${name} is not set. Run this suite through test/e2e.`);
    }

    return value;
}

export async function capture(page: Page, name: string): Promise<void> {
    await page.screenshot({path: `../.data/screenshots/live/${name}.png`, fullPage: true, animations: "disabled"});
}

/** Fails a test whose page reported an error, which includes content blocked by the server's own policy. */
export const test = base.extend({
    page: async ({page}, run) => {
        const problems: string[] = [];

        page.on("pageerror", error => problems.push(error.message));

        page.on("console", message => {
            // The browser logs every refused request, and being signed out is a normal answer.
            if (message.type() === "error" && !message.text().includes("status of 401")) {
                problems.push(`${message.text()} (${message.location().url})`);
            }
        });

        await run(page);

        expect(problems).toEqual([]);
    },
});
