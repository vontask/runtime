import { mkdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";
import { startServer } from "./server.mjs";

const docsRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const output = process.env.DOCS_SCREENSHOTS ?? join(docsRoot, "..", ".data", "docs-screenshots");
const dist = join(docsRoot, "dist");

const shots = [
    { name: "landing", path: "/", fullPage: true },
    { name: "overview", path: "/getting-started", fullPage: false },
    { name: "api", path: "/reference/api/operations/getbuild", fullPage: false },
    { name: "cli", path: "/reference/cli/workspace", fullPage: false },
    { name: "planned", path: "/loop/policies", fullPage: false },
];

const viewports = [
    { name: "desktop", width: 1440, height: 900 },
    { name: "phone", width: 360, height: 800 },
];

mkdirSync(output, { recursive: true });
const server = await startServer(dist);
const browser = await chromium.launch();

try {
    for (const theme of ["dark", "light"]) {
        for (const viewport of viewports) {
            const context = await browser.newContext({
                colorScheme: theme,
                viewport: { width: viewport.width, height: viewport.height },
                reducedMotion: "reduce",
                deviceScaleFactor: 1,
            });

            for (const shot of shots) {
                const page = await context.newPage();
                await page.goto(`${server.url}${shot.path}`, { waitUntil: "networkidle" });
                await page.evaluate(() => document.fonts.ready);
                await page.screenshot({
                    path: join(output, `${shot.name}-${theme}-${viewport.name}.png`),
                    fullPage: shot.fullPage,
                });
                await page.close();
            }

            const contact = await context.newPage();
            await contact.goto(`${server.url}/`, { waitUntil: "networkidle" });
            await contact.locator("button[data-open-modal]").click();
            const input = contact.locator("#starlight__search input.pagefind-ui__search-input");
            await input.waitFor({ state: "visible" });
            await input.fill("effective permissions");
            await contact.locator(".pagefind-ui__result a").first().waitFor({ state: "visible" });
            await contact.waitForTimeout(300);
            await contact.screenshot({
                path: join(output, `search-${theme}-${viewport.name}.png`),
                fullPage: false,
            });
            await contact.close();

            if (viewport.name === "phone") {
                const menu = await context.newPage();
                await menu.goto(`${server.url}/getting-started`, { waitUntil: "networkidle" });
                await menu.locator("button.sl-menu-button").click();
                await menu.waitForTimeout(300);
                await menu.screenshot({
                    path: join(output, `menu-${theme}-${viewport.name}.png`),
                    fullPage: false,
                });
                await menu.close();
            }

            await context.close();
        }
    }
} finally {
    await browser.close();
    await server.close();
}

console.log(`Screenshots written to ${output}`);
