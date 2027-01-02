import {expect, test, type Page} from "@playwright/test";

import type {Schema} from "../../src/api/client";
import {FRAME_BOOTSTRAP} from "./frame-bootstrap";
import * as plugin from "./plugin-fixtures";
import {uuid} from "./fixtures";
import {serve, Status, type Overrides} from "./serve";

const BASE = "/tidewater";
const OUTPUT = "../.data/screenshots";
const ACTIVATION = `extensions/activations/${plugin.ACTIVATION_ID}`;

const FRAME_HTML = `<!doctype html>
<html>
    <head><meta charset="utf-8"><title>Plugin part</title></head>
    <body>
        <h3>Server status</h3>
        <p>All systems nominal.</p>
        <script>${FRAME_BOOTSTRAP}</script>
        <script>
            const identifier = () => crypto.randomUUID();
            window.addEventListener("message", event => {
                if (event.data && event.data.type === "connect" && event.ports && event.ports[0]) {
                    const port = event.ports[0];
                    window.__port = port;
                    port.onmessage = received => {
                        const message = received.data;
                        if (message.type === "context") {
                            port.postMessage({v: 1, id: identifier(), type: "resize", height: 200});
                            port.postMessage({
                                v: 1,
                                id: identifier(),
                                type: "request",
                                requestId: identifier(),
                                operationId: "instance.list",
                                parameters: {limit: 2},
                                idempotencyKey: "plugin-test-1",
                            });
                        } else if (message.type === "response") {
                            document.body.dataset["request"] = JSON.stringify(message);
                        }
                    };
                    port.start();
                }
            });
            window.dispatchEvent(new Event("runtime-extension-connect"));
        </script>
    </body>
</html>`;

async function serveFrame(page: Page, body: string = FRAME_HTML): Promise<string[]> {
    const requested: string[] = [];

    await page.route(url => url.pathname.startsWith("/extensions/"), async route => {
        requested.push(route.request().url());

        await route.fulfill({
            status: 200,
            headers: {
                "Content-Type": "text/html; charset=utf-8",
                "Access-Control-Allow-Origin": "*",
                "Cache-Control": "public, max-age=31536000, immutable",
            },
            body,
        });
    });

    return requested;
}

const DETAIL_OVERRIDES: Overrides = {
    "extensions/state": plugin.EXTENSION_STATE_ENABLED,
    [ACTIVATION]: plugin.activation(),
    [`${ACTIVATION}/approvals`]: {items: plugin.APPROVED_REQUESTS},
    [`${ACTIVATION}/settings`]: plugin.PLUGIN_SETTINGS,
    [`${ACTIVATION}/logs`]: plugin.PLUGIN_LOGS,
};

test("activate a plugin, review its requests, and approve them", async ({page}) => {
    let approved = false;

    const pendingActivation = (): plugin.PluginActivation => plugin.activation({
        state: approved ? "active" : "pending_approval",
        pendingApprovals: approved ? 0 : 1,
        revision: approved ? 5 : 4,
    });

    const approvals = (): {items: readonly unknown[]} => ({
        items: approved
            ? plugin.APPROVED_REQUESTS.map(item => item.id === plugin.APPROVAL_READ
                ? {...item, state: "approved", decidedBy: {kind: "user", id: "mira", name: "Mira Okafor"}}
                : item)
            : [
                plugin.approval(),
                ...plugin.APPROVED_REQUESTS.filter(item => item.id !== plugin.APPROVAL_READ),
            ],
    });

    await serve(page, {
        "extensions/available": {items: [plugin.AVAILABLE_PLUGIN]},
        "extensions/activations": () => plugin.activationPage([pendingActivation()]),
        ["POST extensions/activations"]: () => pendingActivation(),
        [ACTIVATION]: () => pendingActivation(),
        [`POST ${ACTIVATION}/approvals/${plugin.APPROVAL_READ}`]: () => {
            approved = true;

            return new Status(204, null);
        },
        [`${ACTIVATION}/approvals`]: () => approvals(),
        [`${ACTIVATION}/settings`]: plugin.PLUGIN_SETTINGS,
        [`${ACTIVATION}/logs`]: plugin.PLUGIN_LOGS,
    });

    await page.goto(`${BASE}/extensions`);

    await expect(page.getByRole("heading", {level: 1, name: "Plugins"})).toBeVisible();
    await expect(page.getByText("Server status").first()).toBeVisible();
    await expect(page.getByText("Waiting for approval").first()).toBeVisible();
    await expect(page.getByText("acme/server-status").first()).toBeVisible();
    await page.screenshot({path: `${OUTPUT}/plugin-list.png`, fullPage: true});

    await page.getByRole("button", {name: "Activate"}).click();

    const dialog = page.getByRole("dialog");

    await expect(dialog.getByRole("heading", {name: "Activate Server status"})).toBeVisible();
    await page.screenshot({path: `${OUTPUT}/plugin-activate-dialog.png`, fullPage: true});
    await dialog.getByRole("button", {name: "Request activation"}).click();

    await expect(page).toHaveURL(new RegExp(`${BASE}/extensions/${plugin.ACTIVATION_ID}$`));
    await expect(page.getByRole("heading", {level: 1, name: "Server status"})).toBeVisible();
    await expect(page.getByText("Waiting for approval").first()).toBeVisible();
    await expect(page.getByText("Read instances").first()).toBeVisible();
    await expect(page.getByText("See instances, their state and their measured use.")).toBeVisible();
    await expect(page.getByText("Connect to status.example.com")).toBeVisible();
    await expect(page.getByText("Run the refresh schedule")).toBeVisible();
    await expect(page.getByText("Store up to 1.0 MiB")).toBeVisible();
    await page.screenshot({path: `${OUTPUT}/plugin-activation-approval.png`, fullPage: true});

    const decision = page.waitForRequest(request =>
        request.method() === "POST" && request.url().includes(`/approvals/${plugin.APPROVAL_READ}`));

    await page.getByRole("button", {name: "Approve", exact: true}).click();

    const decisionBody: unknown = (await decision).postDataJSON();

    expect(decisionBody).toMatchObject({decision: "approve", revision: 4});

    await expect(page.getByText("Active").first()).toBeVisible();
    await expect(page.getByRole("button", {name: "Approve", exact: true})).toHaveCount(0);
    await expect(page.getByText("Approved requests")).toBeVisible();
    await page.screenshot({path: `${OUTPUT}/plugin-activation-active.png`, fullPage: true});
});

test("save a write-only secret setting without ever displaying it", async ({page}) => {
    let savedBody: unknown;
    let revision = 3;

    await serve(page, {
        ...DETAIL_OVERRIDES,
        [`${ACTIVATION}/settings`]: () => ({
            ...plugin.PLUGIN_SETTINGS,
            revision,
            secretSet: {apiToken: true},
        }),
        [`PUT ${ACTIVATION}/settings`]: (address: URL) => {
            void address;
            revision += 1;

            return {
                ...plugin.PLUGIN_SETTINGS,
                revision,
                secretSet: {apiToken: true},
            };
        },
    });

    page.on("request", request => {
        if (request.method() === "PUT" && request.url().endsWith("/settings")) {
            savedBody = request.postDataJSON();
        }
    });

    await page.goto(`${BASE}/extensions/${plugin.ACTIVATION_ID}`);

    const token = page.getByLabel("API token");

    await expect(token).toHaveAttribute("type", "password");
    await expect(token).toHaveValue("");
    await expect(page.getByText("A value is stored.").first()).toBeVisible();
    await expect(page.getByText(/never shown again/).first()).toBeVisible();

    await token.fill("s3cret-status-token");
    await page.getByRole("button", {name: "Save settings"}).click();

    await expect.poll(() => savedBody).toBeDefined();
    expect(savedBody).toMatchObject({revision: 3, values: {apiToken: "s3cret-status-token"}});
    await expect(page.getByLabel("API token")).toHaveValue("");
    await expect(page.locator("body")).not.toContainText("s3cret-status-token");
    await expect(page.getByText("Settings saved").first()).toBeVisible();
    await page.screenshot({path: `${OUTPUT}/plugin-settings.png`, fullPage: true});
});

test("a degraded plugin explains why, places no frames, and can be retried", async ({page}) => {
    const degraded = plugin.activation({
        state: "degraded",
        failureCount: 5,
        degradedReason: "The status API failed five times in a minute.",
        circuitUntil: "2026-11-30T05:20:00Z",
    });

    let retried = false;

    const current = (): plugin.PluginActivation => retried ? plugin.activation({revision: 4}) : degraded;

    await serve(page, {
        ...DETAIL_OVERRIDES,
        "extensions/activations": () => plugin.activationPage([current()]),
        [ACTIVATION]: () => current(),
        [`POST ${ACTIVATION}/retry`]: () => {
            retried = true;

            return current();
        },
    });

    await page.goto(`${BASE}/extensions/${plugin.ACTIVATION_ID}`);

    await expect(page.getByText("Degraded").first()).toBeVisible();
    await expect(page.getByText("The status API failed five times in a minute.").first()).toBeVisible();
    await expect(page.getByText(/Calls stay refused until/)).toBeVisible();
    await expect(page.getByRole("button", {name: "Retry"})).toBeVisible();
    await expect(page.locator("iframe")).toHaveCount(0);
    await page.screenshot({path: `${OUTPUT}/plugin-degraded.png`, fullPage: true});

    await page.goto(`${BASE}/extensions`);
    await expect(page.getByText("The status API failed five times in a minute.")).toBeVisible();
    await expect(page.getByText("Degraded").first()).toBeVisible();

    await page.goto(`${BASE}/extensions/${plugin.ACTIVATION_ID}`);
    await page.getByRole("button", {name: "Retry"}).click();
    await expect(page.getByText("Active").first()).toBeVisible();
});

test("activation at a chosen scope sends that scope", async ({page}) => {
    const scoped = plugin.activation({
        scopeId: uuid("bots"),
        state: "pending_approval",
        pendingApprovals: 1,
        revision: 4,
    });

    await serve(page, {
        "extensions/available": {items: [plugin.AVAILABLE_PLUGIN]},
        "extensions/activations": plugin.activationPage([]),
        ["POST extensions/activations"]: scoped,
        [ACTIVATION]: scoped,
        [`${ACTIVATION}/approvals`]: {items: [plugin.approval()]},
        [`${ACTIVATION}/settings`]: plugin.PLUGIN_SETTINGS,
        [`${ACTIVATION}/logs`]: plugin.PLUGIN_LOGS,
    });

    await page.goto(`${BASE}/extensions`);
    await page.getByRole("button", {name: "Activate"}).click();

    const dialog = page.getByRole("dialog");

    await dialog.getByLabel("Applies to").selectOption({label: "Discord bots (group)"});

    const request = page.waitForRequest(candidate =>
        candidate.method() === "POST" && candidate.url().endsWith("/extensions/activations"));

    await dialog.getByRole("button", {name: "Request activation"}).click();

    const body: unknown = (await request).postDataJSON();

    expect(body).toEqual({packageId: "acme/server-status", scopeId: uuid("bots")});
    await expect(page.getByText("for the group Discord bots")).toBeVisible();
});

test("updates, rolls back, deactivates, reactivates and removes with data confirmation", async ({page}) => {
    const newer: Schema<"ExtensionAvailablePlugin"> = {
        ...plugin.AVAILABLE_PLUGIN,
        version: "1.2.0",
        manifest: {...plugin.PLUGIN_MANIFEST, version: "1.2.0"},
    };

    let revision = 3;

    let current = plugin.activation({
        version: "1.1.0",
        versionId: uuid("version-status-110"),
        revision,
    });

    let removed = false;
    let patches = 0;
    let deleteQuery: URLSearchParams | undefined;

    await serve(page, {
        ...DETAIL_OVERRIDES,
        "extensions/available": {items: [newer]},
        "extensions/activations": () => plugin.activationPage(removed ? [] : [current]),
        [ACTIVATION]: () => current,
        [`POST ${ACTIVATION}/update`]: () => {
            revision += 1;
            current = plugin.activation({previousVersion: "1.1.0", revision});

            return current;
        },
        [`POST ${ACTIVATION}/rollback`]: () => {
            revision += 1;

            current = plugin.activation({
                version: "1.1.0",
                versionId: uuid("version-status-110"),
                previousVersion: "1.2.0",
                revision,
            });

            return current;
        },
        [`PATCH ${ACTIVATION}`]: () => {
            revision += 1;
            patches += 1;
            current = {...current, state: patches === 1 ? "disabled" : "active", revision};

            return current;
        },
        [`DELETE ${ACTIVATION}`]: (address: URL) => {
            deleteQuery = address.searchParams;
            removed = true;

            return new Status(204, null);
        },
    });

    await page.goto(`${BASE}/extensions/${plugin.ACTIVATION_ID}`);

    await expect(page.getByText("Active").first()).toBeVisible();
    await expect(page.getByText("1.1.0").first()).toBeVisible();

    const updateRequest = page.waitForRequest(request =>
        request.method() === "POST" && request.url().endsWith("/update"));

    await page.getByRole("button", {name: "Update to 1.2.0"}).click();
    await page.getByRole("dialog").getByRole("button", {name: "Update plugin"}).click();

    const updateBody: unknown = (await updateRequest).postDataJSON();

    expect(updateBody).toMatchObject({revision: 3, version: "1.2.0"});
    await expect(page.getByText("1.2.0").first()).toBeVisible();

    const rollbackRequest = page.waitForRequest(request =>
        request.method() === "POST" && request.url().endsWith("/rollback"));

    await page.getByRole("button", {name: "Roll back to 1.1.0"}).click();
    await page.getByRole("dialog").getByRole("button", {name: "Roll back"}).click();

    const rollbackBody: unknown = (await rollbackRequest).postDataJSON();

    expect(rollbackBody).toMatchObject({revision: 4, version: "1.1.0"});
    await expect(page.getByText("1.1.0").first()).toBeVisible();

    await page.getByRole("button", {name: "Deactivate"}).click();
    await page.getByRole("dialog").getByRole("button", {name: "Deactivate plugin"}).click();
    await expect(page.getByRole("button", {name: "Activate again"})).toBeVisible();
    await expect(page.getByText("Inactive").first()).toBeVisible();

    await page.getByRole("button", {name: "Activate again"}).click();
    await expect(page.getByText("Active").first()).toBeVisible();

    await page.getByRole("button", {name: "Remove", exact: true}).click();

    const dialog = page.getByRole("dialog");

    await expect(dialog.getByRole("heading", {name: "Remove Server status"})).toBeVisible();
    await dialog.getByRole("checkbox", {name: /Also delete the data/}).check();
    await expect(dialog.getByRole("button", {name: "Remove plugin and delete data"})).toBeVisible();
    await page.screenshot({path: `${OUTPUT}/plugin-remove-dialog.png`, fullPage: true});

    const deleteRequest = page.waitForRequest(request => request.method() === "DELETE");

    await dialog.getByRole("button", {name: "Remove plugin and delete data"}).click();
    await deleteRequest;

    expect(deleteQuery?.get("deleteStorage")).toBe("true");
    expect(deleteQuery?.get("revision")).toBe(String(revision));
    await expect(page).toHaveURL(new RegExp(`${BASE}/extensions$`));
    await expect(page.getByText("No plugins are activated in this workspace yet")).toBeVisible();
});

test("an active plugin places its widget, navigation page and instance panel", async ({page}) => {
    const frameRequests = await serveFrame(page);
    const active = plugin.activation();
    const requested: string[] = [];

    page.on("request", request => {
        if (request.url().includes("/requests")) {
            requested.push(request.url());
        }
    });

    await serve(page, {
        "extensions/state": plugin.EXTENSION_STATE_ENABLED,
        "extensions/activations": plugin.activationPage([active]),
        [ACTIVATION]: active,
        [`${ACTIVATION}/requests`]: {result: {items: [{id: "instance-1"}]}},
        [`${ACTIVATION}/approvals`]: {items: plugin.APPROVED_REQUESTS},
        [`${ACTIVATION}/settings`]: plugin.PLUGIN_SETTINGS,
        [`${ACTIVATION}/logs`]: plugin.PLUGIN_LOGS,
    });

    await page.goto(`${BASE}`);

    const widget = page.locator("[data-plugin-part=\"acme/server-status\"]");

    await expect(widget).toBeVisible();
    await expect(page.getByRole("heading", {level: 2, name: "Server status"})).toBeVisible();
    await expect(widget.getByText("Experimental plugin")).toBeVisible();
    await expect(widget.getByText("Manage plugin")).toBeVisible();
    await expect(page.locator("[data-frame-state=ready]")).toBeVisible();
    await expect(page.frameLocator("iframe[title='Server status']").getByText("All systems nominal.")).toBeVisible();

    // The frame's request reaches the activation's request endpoint with its idempotency key.
    await expect.poll(() => page.frameLocator("iframe[title='Server status']")
        .locator("body").getAttribute("data-request")).toContain("\"ok\":true");

    expect(requested.some(url => url.endsWith(`/activations/${plugin.ACTIVATION_ID}/requests`))).toBe(true);
    await widget.scrollIntoViewIfNeeded();
    await page.screenshot({path: `${OUTPUT}/plugin-widget.png`, fullPage: true});

    // The plugin page appears in workspace navigation and renders its own frame.
    await page.getByRole("link", {name: "Servers (plugin Server status)"}).click();
    await expect(page).toHaveURL(new RegExp(`${BASE}/plugin-pages/${plugin.ACTIVATION_ID}/servers$`));
    await expect(page.getByRole("heading", {level: 1, name: "Servers"})).toBeVisible();
    await expect(page.frameLocator("iframe[title='Servers']").getByText("All systems nominal.")).toBeVisible();
    await page.screenshot({path: `${OUTPUT}/plugin-page.png`, fullPage: true});

    // An instance page carries the instance panel for the same activation.
    await page.goto(`${BASE}/instances/${uuid("instance/north/production/1")}`);

    await expect(page.getByRole("heading", {level: 2, name: "Instance status"})).toBeVisible();
    await expect(page.locator("[data-plugin-part=\"acme/server-status\"] iframe")).toBeVisible();
    expect(frameRequests.length).toBeGreaterThanOrEqual(3);
});

test("a frame that does not answer is replaced by the error card without blocking the page", async ({page}) => {
    const active = plugin.activation();

    await serve(page, {
        "extensions/state": plugin.EXTENSION_STATE_ENABLED,
        "extensions/activations": plugin.activationPage([active]),
    });

    await serveFrame(page, "<!doctype html><html><body><p>Silent frame</p></body></html>");

    await page.goto(`${BASE}`);

    await expect(page.getByRole("heading", {level: 1, name: "Tidewater"})).toBeVisible();

    const alert = page.getByRole("alert").filter({hasText: "Server status did not load"});

    await expect(alert).toBeVisible({timeout: 12_000});
    await expect(alert.getByText(/The rest of the page is unaffected/)).toBeVisible();

    await expect(alert.getByRole("link", {name: "Manage plugin"}))
        .toHaveAttribute("href", `${BASE}/extensions/${plugin.ACTIVATION_ID}`);

    await expect(page.getByRole("heading", {level: 1, name: "Tidewater"})).toBeVisible();
    await alert.scrollIntoViewIfNeeded();
    await page.screenshot({path: `${OUTPUT}/plugin-frame-failed.png`, fullPage: true});
});

test("safe mode loads no plugin frames", async ({page}) => {
    const active = plugin.activation();
    const requested = await serveFrame(page);

    await serve(page, {
        "extensions/state": plugin.EXTENSION_STATE_ENABLED,
        "extensions/activations": plugin.activationPage([active]),
    });

    await page.goto(`${BASE}?safe-mode=1`);

    await expect(page.getByRole("complementary", {name: "Safe mode"})).toBeVisible();
    await expect(page.getByRole("heading", {level: 1, name: "Tidewater"})).toBeVisible();
    await expect(page.locator("iframe")).toHaveCount(0);
    await expect(page.locator("[data-plugin-part]")).toHaveCount(0);
    expect(requested).toEqual([]);
    await page.screenshot({path: `${OUTPUT}/plugin-safe-mode.png`, fullPage: true});
});

test("extensions switched off load no plugin frames", async ({page}) => {
    const active = plugin.activation();
    const requested = await serveFrame(page);

    await serve(page, {
        "extensions/activations": plugin.activationPage([active], false),
    });

    await page.goto(`${BASE}`);

    await expect(page.getByRole("heading", {level: 1, name: "Tidewater"})).toBeVisible();
    await expect(page.locator("iframe")).toHaveCount(0);
    await expect(page.locator("[data-plugin-part]")).toHaveCount(0);
    expect(requested).toEqual([]);
});

test("a workspace page without plugins is unchanged", async ({page}) => {
    const requested = await serveFrame(page);

    await serve(page, {
        "extensions/state": plugin.EXTENSION_STATE_ENABLED,
        "extensions/activations": plugin.activationPage([]),
    });

    await page.goto(`${BASE}`);

    await expect(page.getByRole("heading", {level: 1, name: "Tidewater"})).toBeVisible();
    await expect(page.getByRole("heading", {name: "Needs attention"})).toBeVisible();
    await expect(page.locator("iframe")).toHaveCount(0);
    await expect(page.locator("[data-plugin-part]")).toHaveCount(0);
    await expect(page.getByText("Experimental plugin")).toHaveCount(0);
    await expect(page.getByText("Server status")).toHaveCount(0);
    expect(requested).toEqual([]);
    await page.screenshot({path: `${OUTPUT}/plugin-overview-plain.png`, fullPage: true});
});
