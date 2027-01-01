import {expect, test} from "@playwright/test";
import type {Page} from "@playwright/test";

import {FRAME_BOOTSTRAP} from "./frame-bootstrap";
import * as plugin from "./plugin-fixtures";
import {serve} from "./serve";

const BASE = "/tidewater";
const DIGEST = plugin.PLUGIN_DIGEST;
const PREFIX = `/extensions/${DIGEST}/`;
const ACTIVATION = `extensions/activations/${plugin.ACTIVATION_ID}`;

function pageHTML(script: string, bootstrap: string = FRAME_BOOTSTRAP): string {
    return `<!doctype html><html><body><script>${bootstrap}</script><script>${script}</script></body></html>`;
}

async function openRace(
    page: Page,
    files: Readonly<Record<string, string>>,
    requested: string[],
): Promise<void> {
    await page.route(url => url.pathname.startsWith(PREFIX), route => {
        const path = new URL(route.request().url()).pathname.slice(PREFIX.length);
        const body = files[path];

        if (body === undefined) {
            return route.fulfill({status: 404, body: ""});
        }

        return route.fulfill({
            status: 200,
            headers: {
                "Content-Type": "text/html; charset=utf-8",
                "Access-Control-Allow-Origin": "*",
            },
            body,
        });
    });

    page.on("request", request => {
        if (request.url().includes("/requests")) {
            requested.push(request.url());
        }
    });

    await serve(page, {
        "extensions/state": plugin.EXTENSION_STATE_ENABLED,
        "extensions/activations": plugin.activationPage([plugin.activation()]),
        [`${ACTIVATION}/requests`]: {result: {ok: true}},
    });

    await page.goto(BASE);
}

test("a frame that navigates before its first load never gets a bridge port", async ({page}) => {
    const requested: string[] = [];

    await openRace(page, {
        "dashboard/overview.html": pageHTML(
            `location.replace("${PREFIX}second.html");`,
        ),
        "second.html": pageHTML("window.__second = true;"),
    }, requested);

    const alert = page.getByRole("alert");

    await expect(alert).toContainText("Server status is unavailable");
    await expect(page.locator("[data-frame-state=ready]")).toHaveCount(0);
    expect(requested).toEqual([]);
});

test("a frame that navigates after load and before the handshake never gets a bridge port", async ({page}) => {
    const requested: string[] = [];

    await openRace(page, {
        "dashboard/overview.html": pageHTML(
            `window.addEventListener("message", event => {
                if (event.data && event.data.type === "challenge") {
                    location.replace("${PREFIX}second.html");
                }
            });`,
            FRAME_BOOTSTRAP,
        ),
        "second.html": pageHTML("window.__second = true;"),
    }, requested);

    const alert = page.getByRole("alert");

    await expect(alert).toContainText("Server status is unavailable");
    await expect(page.locator("[data-frame-state=ready]")).toHaveCount(0);
    expect(requested).toEqual([]);
});

test("a frame that navigates after the handshake loses its port", async ({page}) => {
    const requested: string[] = [];

    await openRace(page, {
        "dashboard/overview.html": pageHTML(`
window.addEventListener("message", event => {
    if (!event.data || event.data.type !== "connect" || !event.ports[0]) {
        return;
    }
    const port = event.ports[0];
    port.onmessage = received => {
        const message = received.data;
        if (message.type === "context") {
            port.postMessage({
                v: 1,
                id: crypto.randomUUID(),
                type: "request",
                requestId: crypto.randomUUID(),
                method: "GET /probe",
            });
        } else if (message.type === "response") {
            location.replace("${PREFIX}second.html");
        }
    };
    port.start();
});
window.dispatchEvent(new Event("runtime-extension-connect"));`),
        "second.html": pageHTML("window.__second = true;"),
    }, requested);

    const alert = page.getByRole("alert");

    await expect(alert).toContainText("Server status is unavailable");
    await expect(page.locator("[data-frame-state=ready]")).toHaveCount(0);
    expect(requested.length).toBeGreaterThan(0);
});
