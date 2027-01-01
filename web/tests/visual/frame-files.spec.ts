import {expect, test} from "@playwright/test";
import type {BrowserContext, Page} from "@playwright/test";

const PORT = process.env["VISUAL_PORT"] ?? "4173";
const ORIGIN = `http://127.0.0.1:${PORT}`;
const DIGEST = "a".repeat(64);
const PREFIX = `/extensions/${DIGEST}/`;

const MEDIA_TYPES: Readonly<Record<string, string>> = {
    "attack.html": "text/html; charset=utf-8",
    "attack.svg": "image/svg+xml",
    "attack.xml": "application/xml",
    "attack.xhtml": "application/xhtml+xml",
};

const ATTACK_SCRIPT = `
(async () => {
    function attempt(fn) {
        try { return String(fn()); } catch (error) { return "ERR:" + error.name; }
    }
    const result = {
        cookie: attempt(() => document.cookie),
        local: attempt(() => localStorage.getItem("runtime-secret")),
        session: attempt(() => sessionStorage.getItem("runtime-secret")),
        fetch: "pending",
    };
    try {
        const response = await fetch("/api/secret");
        result.fetch = await response.text();
    } catch (error) {
        result.fetch = "ERR:" + error.name;
    }
    const report = "RESULT:" + JSON.stringify(result);
    document.title = report;
    document.documentElement?.setAttribute("data-attack-result", report);
})();
`;

const FILES: Readonly<Record<string, string>> = {
    "attack.js": ATTACK_SCRIPT,
    "attack.html": `<!doctype html><html><body><script src="${PREFIX}attack.js"></script></body></html>`,
    "attack.svg": `<svg xmlns="http://www.w3.org/2000/svg" width="80" height="80"><script href="${PREFIX}attack.js"/><rect width="80" height="80"/></svg>`,
    "attack.xml": `<?xml version="1.0"?><root xmlns:x="http://www.w3.org/1999/xhtml"><x:script src="${PREFIX}attack.js"/></root>`,
    "attack.xhtml": `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><script src="${PREFIX}attack.js"/></body></html>`,
};

function headers(name: string, destination: string, attach: boolean): Record<string, string> {
    const contentType = name === "attack.js"
        ? "text/javascript; charset=utf-8"
        : MEDIA_TYPES[name] ?? "application/octet-stream";

    const document = contentType === "text/html; charset=utf-8"
        || contentType === "image/svg+xml"
        || contentType === "application/xml"
        || contentType === "application/xhtml+xml";

    const result: Record<string, string> = {
        "Content-Type": contentType,
        "Access-Control-Allow-Origin": "*",
        "X-Content-Type-Options": "nosniff",
        "Cache-Control": "public, max-age=31536000, immutable",
        "Content-Security-Policy": `default-src 'none'; script-src ${ORIGIN}${PREFIX}; `
            + `style-src ${ORIGIN}${PREFIX} 'unsafe-inline'; img-src ${ORIGIN}${PREFIX} data:; `
            + `font-src ${ORIGIN}${PREFIX} data:; connect-src 'none'; form-action 'none'; base-uri 'none'; `
            + `frame-ancestors ${ORIGIN}; sandbox allow-scripts`,
        "Connection-Allowlist": `("${ORIGIN}${PREFIX}*"); redirects=block; webrtc=block`,
        "Cross-Origin-Opener-Policy": "same-origin",
        "Cross-Origin-Resource-Policy": "cross-origin",
        "X-DNS-Prefetch-Control": "off",
    };

    if (attach && document && (contentType !== "text/html; charset=utf-8"
        || ["document", "object", "embed", "frame"].includes(destination))) {
        result["Content-Disposition"] = 'attachment; filename="' + name + '"';
    }

    return result;
}

async function instrument(
    context: BrowserContext,
    attach: boolean,
    destination: string,
): Promise<{readonly apiRequests: string[]; readonly scriptRequests: string[]}> {
    const apiRequests: string[] = [];
    const scriptRequests: string[] = [];

    await context.route(`${ORIGIN}/api/secret`, route => {
        apiRequests.push(route.request().url());

        return route.fulfill({
            status: 200,
            headers: {"Content-Type": "application/json"},
            body: JSON.stringify({secret: "dashboard-api-secret"}),
        });
    });

    await context.route(`${ORIGIN}/__signed-in.html`, route => route.fulfill({
        status: 200,
        headers: {"Content-Type": "text/html; charset=utf-8"},
        body: `<!doctype html><html><body><h1>Dashboard</h1><script>
document.cookie = "runtime_session=dashboard-secret; path=/";
localStorage.setItem("runtime-secret", "dashboard-local-secret");
sessionStorage.setItem("runtime-secret", "dashboard-session-secret");
</script></body></html>`,
    }));

    await context.route(url => url.pathname.startsWith(PREFIX), route => {
        const name = new URL(route.request().url()).pathname.slice(PREFIX.length);
        const body = FILES[name];

        if (body === undefined) {
            return route.fulfill({status: 404, body: ""});
        }

        if (name === "attack.js") {
            scriptRequests.push(route.request().url());
        }

        return route.fulfill({
            status: 200,
            headers: headers(name, destination, attach),
            body,
        });
    });

    return {apiRequests, scriptRequests};
}

test("direct and embedded SVG, XML, XHTML and HTML files never run in the dashboard origin", async ({browser}) => {
    for (const name of Object.keys(MEDIA_TYPES)) {
        const context = await browser.newContext();
        const {apiRequests} = await instrument(context, true, "document");

        try {
            const page: Page = await context.newPage();

            await page.goto(`${ORIGIN}/__signed-in.html`);

            const downloadPromise = page.waitForEvent("download", {timeout: 2_000}).catch(() => null);

            await page.goto(`${ORIGIN}${PREFIX}${name}`, {waitUntil: "commit"}).catch(() => undefined);

            const download = await downloadPromise;

            expect(download, name).not.toBeNull();
            expect(apiRequests, name).toEqual([]);
            await expect(page.locator("body")).not.toContainText("dashboard-secret");
        } finally {
            await context.close();
        }
    }

    for (const name of Object.keys(MEDIA_TYPES)) {
        const context = await browser.newContext();
        const {apiRequests} = await instrument(context, true, "object");

        try {
            const page = await context.newPage();

            await page.goto(`${ORIGIN}/__signed-in.html`);

            await page.evaluate(url => {
                const object = document.createElement("object");

                object.id = "target";
                object.data = url;
                document.body.append(object);
            }, `${ORIGIN}${PREFIX}${name}`);

            await page.waitForLoadState("networkidle").catch(() => undefined);

            const loaded = page.frames().some(frame => frame.url().includes(PREFIX));

            expect(loaded, name).toBe(false);
            expect(apiRequests, name).toEqual([]);
        } finally {
            await context.close();
        }
    }
});

test("the package sandbox keeps hostile files opaque when they are rendered", async ({browser}) => {
    for (const name of Object.keys(MEDIA_TYPES)) {
        const context = await browser.newContext();
        const {apiRequests} = await instrument(context, false, "document");

        try {
            const page = await context.newPage();

            await page.goto(`${ORIGIN}/__signed-in.html`);
            await page.goto(`${ORIGIN}${PREFIX}${name}`);

            const settled = await page.waitForFunction(
                () => document.documentElement?.getAttribute("data-attack-result")?.startsWith("RESULT:") === true,
                undefined,
                {timeout: 4_000},
            ).then(() => true, () => false);

            expect(settled, name).toBe(true);

            const title = await page.evaluate(
                () => document.documentElement?.getAttribute("data-attack-result") ?? "",
            );

            expect(title, name).toContain('"cookie":"ERR:SecurityError"');
            expect(title, name).toContain('"local":"ERR:SecurityError"');
            expect(title, name).toContain('"session":"ERR:SecurityError"');
            expect(title, name).not.toContain("dashboard-secret");
            expect(apiRequests, name).toEqual([]);
        } finally {
            await context.close();
        }
    }

    for (const name of Object.keys(MEDIA_TYPES)) {
        const context = await browser.newContext();
        const {apiRequests} = await instrument(context, false, "object");

        try {
            const page = await context.newPage();

            await page.goto(`${ORIGIN}/__signed-in.html`);

            await page.evaluate(url => {
                const object = document.createElement("object");

                object.id = "target";
                object.data = url;
                object.style.width = "120px";
                object.style.height = "120px";
                document.body.append(object);
            }, `${ORIGIN}${PREFIX}${name}`);

            const frame = page.frames().find(candidate => candidate.url().includes(`${PREFIX}${name}`));

            if (frame !== undefined) {
                await frame.waitForFunction(
                    () => document.documentElement?.getAttribute("data-attack-result")?.startsWith("RESULT:") === true,
                    undefined,
                    {timeout: 2_000},
                ).catch(() => null);

                const title = await frame.evaluate(
                    () => document.documentElement?.getAttribute("data-attack-result") ?? "",
                );

                if (title.startsWith("RESULT:")) {
                    expect(title, name).toContain('"cookie":"ERR:SecurityError"');
                    expect(title, name).not.toContain("dashboard-secret");
                }
            }

            expect(apiRequests, name).toEqual([]);
        } finally {
            await context.close();
        }
    }
});
