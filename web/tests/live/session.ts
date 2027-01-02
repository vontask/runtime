import {join} from "node:path";

import {
    expect,
    test as base,
    type Browser,
    type BrowserContext,
    type Page,
    type Request,
    type Response,
} from "@playwright/test";

/** What the browser reports for a request it ended because the machine gained or lost a network. */
const NETWORK_CHANGED = "net::ERR_NETWORK_CHANGED";

/** How often one navigation may be made before its failure counts. */
const LOAD_ATTEMPTS = 4;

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

/** Opens a group or an application from the tree, which only the pages of applications show. */
export async function openScope(page: Page, name: string): Promise<void> {
    await page.goto("/tidewater/applications");
    await page.getByRole("treeitem", {name, exact: true}).click();

    await expect(page.getByRole("heading", {name, level: 1, exact: true})).toBeVisible();
}

/** Opens one view of a group or an application, such as its configuration. */
export async function openView(page: Page, name: string, view: string): Promise<void> {
    await openScope(page, name);
    await page.getByRole("navigation", {name: `${name} pages`}).getByRole("link", {name: view}).click();
}

export async function chooseEnvironment(page: Page, name: string): Promise<void> {
    await page.getByRole("navigation", {name: "Environment"}).getByRole("link", {name}).click();
}

/** Lists one folder at a time on every page that opens from now on, rather than a tree beside the open file. */
export async function preferExplorer(page: Page): Promise<void> {
    await page.addInitScript(() => localStorage.setItem("runtime.files.mode", "explorer"));
}

/** Pages whose test expects a policy to refuse something. */
export const refusals = new WeakSet<Page>();

/**
 * Repeats a navigation for which the browser lost the document, a script, or a style sheet to a network change.
 *
 * Other stacks start and stop containers on the same machine while a page loads. The dashboard repeats the requests it
 * makes itself, but the browser never repeats a lost script, so the page would stay blank until the test timed out.
 */
function persist(page: Page): void {
    const goto = page.goto.bind(page);
    const reload = page.reload.bind(page);

    async function settle(navigate: () => Promise<Response | null>): Promise<Response | null> {
        for (let attempt = 1; ; attempt++) {
            const last: boolean = attempt === LOAD_ATTEMPTS;

            let lost = false;

            const notice = (request: Request): void => {
                lost ||= ["script", "stylesheet"].includes(request.resourceType())
                    && request.failure()?.errorText === NETWORK_CHANGED;
            };

            page.on("requestfailed", notice);

            try {
                const response: Response | null = await navigate();

                if (!lost || last) {
                    return response;
                }
            } catch (error) {
                if (last || !(error instanceof Error) || !error.message.includes(NETWORK_CHANGED)) {
                    throw error;
                }
            } finally {
                page.off("requestfailed", notice);
            }

            console.log(`The network changed while ${page.url()} loaded, so it is loaded again.`);
        }
    }

    page.goto = (address, options) => settle(() => goto(address, options));
    page.reload = options => settle(() => reload(options));
}

/** Fails a test whose page reported an error, which includes content blocked by the server's own policy. */
async function watch(page: Page, run: (page: Page) => Promise<void>): Promise<void> {
    const problems: string[] = [];

    page.on("pageerror", error => problems.push(error.message));

    page.on("console", message => {
        // The browser logs every refused request, and being signed out is a normal answer. It also ends requests when
        // the machine gains or loses a network, which starting a container does, and the dashboard repeats those.
        const expected: boolean = message.text().includes("status of 401")
            || message.text().includes(NETWORK_CHANGED)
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

    context.on("page", persist);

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
    page: ({page}, run) => {
        persist(page);

        return watch(page, run);
    },
    ada: ({browser}, run) => admit(browser, "LIVE", run),
    ben: ({browser}, run) => admit(browser, "LIVE_REVIEWER", run),
});
