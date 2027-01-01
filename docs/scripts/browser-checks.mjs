import AxeBuilder from "@axe-core/playwright";
import { chromium } from "@playwright/test";
import { startServer } from "./server.mjs";

const pages = [
    { name: "landing", path: "/" },
    { name: "overview", path: "/getting-started" },
    { name: "diagram", path: "/getting-started/how-runtime-works" },
    { name: "tabs", path: "/getting-started/first-deployment" },
    { name: "table", path: "/concepts/inheritance" },
    { name: "api", path: "/reference/api/operations/getbuild" },
    { name: "cli", path: "/reference/cli/workspace" },
];

const viewports = [
    { name: "desktop", width: 1440, height: 900 },
    { name: "phone", width: 360, height: 800 },
];

const themes = ["dark", "light"];

/** Runs axe, overflow, console, request, and search checks against the built site. */
export async function runBrowserChecks(distDirectory) {
    const server = await startServer(distDirectory);
    const browser = await chromium.launch();
    const failures = [];
    let checks = 0;

    try {
        for (const theme of themes) {
            for (const viewport of viewports) {
                const context = await browser.newContext({
                    colorScheme: theme,
                    viewport: { width: viewport.width, height: viewport.height },
                    reducedMotion: "reduce",
                });

                for (const target of pages) {
                    const page = await context.newPage();
                    const errors = [];

                    page.on("console", (message) => {
                        if (message.type() === "error") {
                            errors.push(`console: ${message.text()}`);
                        }
                    });
                    page.on("pageerror", (error) => errors.push(`page error: ${error.message}`));
                    page.on("requestfailed", (request) => errors.push(`failed request: ${request.url()}`));
                    page.on("response", (response) => {
                        if (response.status() >= 400) {
                            errors.push(`HTTP ${response.status()}: ${response.url()}`);
                        }
                    });
                    page.on("request", (request) => {
                        const url = new URL(request.url());

                        if (url.protocol.startsWith("http") && url.hostname !== "127.0.0.1") {
                            errors.push(`request to another host: ${request.url()}`);
                        }
                    });

                    const response = await page.goto(`${server.url}${target.path}`, { waitUntil: "networkidle" });
                    const label = `${target.name} ${viewport.name} ${theme}`;

                    if (!response || response.status() !== 200) {
                        failures.push(`${label}: page did not load with status 200`);
                    }

                    // Wait for web fonts so that layout and contrast are measured with the real typefaces.
                    await page.evaluate(() => document.fonts.ready);

                    const appliedTheme = await page.evaluate(() => document.documentElement.dataset.theme);

                    if (appliedTheme !== theme) {
                        failures.push(`${label}: expected theme ${theme}, got ${appliedTheme}`);
                    }

                    const overflow = await page.evaluate(() => ({
                        scrollWidth: document.documentElement.scrollWidth,
                        clientWidth: document.documentElement.clientWidth,
                    }));

                    if (overflow.scrollWidth > overflow.clientWidth + 1) {
                        failures.push(
                            `${label}: horizontal overflow (${overflow.scrollWidth}px wider than ${overflow.clientWidth}px)`,
                        );
                    }

                    const results = await new AxeBuilder({ page })
                        .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
                        .analyze();

                    checks++;

                    for (const violation of results.violations) {
                        const nodes = violation.nodes.map((node) => node.target.join(" ")).join("; ");
                        failures.push(`${label}: axe ${violation.id} (${violation.impact}): ${nodes}`);
                    }

                    for (const error of errors) {
                        failures.push(`${label}: ${error}`);
                    }

                    await page.close();
                }

                await context.close();
            }
        }

        const searchFailures = await checkSearch(browser, server.url);

        checks += 1;
        failures.push(...searchFailures);
    } finally {
        await browser.close();
        await server.close();
    }

    return { checks, failures };
}

async function checkSearch(browser, baseUrl) {
    const failures = [];
    const context = await browser.newContext({ colorScheme: "dark", viewport: { width: 1440, height: 900 } });
    const page = await context.newPage();

    try {
        await page.goto(`${baseUrl}/`, { waitUntil: "networkidle" });
        await page.locator("button[data-open-modal]").click();
        const input = page.locator("#starlight__search input.pagefind-ui__search-input");
        await input.waitFor({ state: "visible", timeout: 10000 });
        await input.fill("effective permissions");

        const result = page.locator(".pagefind-ui__result a").first();
        await result.waitFor({ state: "visible", timeout: 15000 });

        const href = await result.getAttribute("href");

        if (!href || !href.includes("/security/effective-permissions")) {
            failures.push(`search: expected the Effective permissions page first, got ${href}`);
        } else {
            await result.click();
            await page.waitForURL(/\/security\/effective-permissions$/, { timeout: 10000 });
            const heading = await page.locator("h1").first().textContent();

            if (!heading?.includes("Effective permissions")) {
                failures.push(`search: landing page heading was ${heading}`);
            }
        }
    } catch (error) {
        failures.push(`search: ${error.message.split("\n")[0]}`);
    } finally {
        await context.close();
    }

    return failures;
}
