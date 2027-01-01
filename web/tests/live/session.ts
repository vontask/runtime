import {join} from "node:path";

import {expect, test as base, type Browser, type BrowserContext, type Page} from "@playwright/test";

export function readSetting(name: string): string {
    const value: string | undefined = process.env[name];

    if (value === undefined || value === "") {
        throw new Error(`${name} is not set. Run this suite through test/e2e.`);
    }

    return value;
}

export async function capture(page: Page, name: string): Promise<void> {
    const directory: string = readSetting("LIVE_SCREENSHOTS");

    await page.screenshot({path: join(directory, `${name}.png`), fullPage: true, animations: "disabled"});
}

export async function openMenu(page: Page, trigger: string, item: string | RegExp): Promise<void> {
    await page.getByRole("button", {name: trigger, exact: true}).click();
    await page.getByRole("menuitem", {name: item, exact: true}).click();
}

/** Pages whose test expects a policy to refuse something. */
export const refusals = new WeakSet<Page>();

/** Fails a test whose page reported an error, which includes content blocked by the server's own policy. */
async function watch(page: Page, run: (page: Page) => Promise<void>): Promise<void> {
    const problems: string[] = [];

    page.on("pageerror", error => problems.push(error.message));

    page.on("console", message => {
        // The browser logs every refused request, and being signed out is a normal answer. It also ends requests when
        // the machine gains or loses a network, which starting a container does, and the dashboard repeats those.
        const expected: boolean = message.text().includes("status of 401")
            || message.text().includes("net::ERR_NETWORK_CHANGED")
            || (refusals.has(page) && /status of (403|409)/.test(message.text()));

        if (message.type() === "error" && !expected) {
            problems.push(`${message.text()} (${message.location().url})`);
        }
    });

    await run(page);

    expect(problems).toEqual([]);
}

export async function signIn(page: Page, email: string, password: string): Promise<void> {
    await page.goto("/");

    await page.getByLabel("Email address").fill(email);
    await page.getByLabel("Password").fill(password);
    await page.getByRole("button", {name: "Sign in"}).click();
    await page.waitForURL("**/tidewater**");
}

type Persona = "LIVE" | "LIVE_REVIEWER";
type StorageState = Awaited<ReturnType<BrowserContext["storageState"]>>;

const signedIn = new Map<Persona, StorageState>();

/** Gives one person a browser of their own, so that two can work at the same time. */
async function admit(
    browser: Browser,
    prefix: Persona,
    run: (page: Page) => Promise<void>,
): Promise<void> {
    const known = signedIn.get(prefix);
    const context = await browser.newContext(known === undefined ? {} : {storageState: known});

    try {
        await watch(await context.newPage(), async page => {
            if (known === undefined) {
                await signIn(page, readSetting(`${prefix}_EMAIL`), readSetting(`${prefix}_PASSWORD`));
                signedIn.set(prefix, await context.storageState());
            } else {
                await page.goto("/tidewater");
            }

            await run(page);
        });
    } finally {
        await context.close();
    }
}

interface People {
    /** The administrator, who makes the changes. */
    readonly ada: Page;
    /** An operator who did not make them. Exists once the member test has added the account. */
    readonly ben: Page;
}

export const test = base.extend<People>({
    page: ({page}, run) => watch(page, run),
    ada: ({browser}, run) => admit(browser, "LIVE", run),
    ben: ({browser}, run) => admit(browser, "LIVE_REVIEWER", run),
});
