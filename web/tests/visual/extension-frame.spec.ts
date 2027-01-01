import {readFileSync} from "node:fs";
import {resolve} from "node:path";

import {expect, test} from "@playwright/test";
import type {Frame, Page} from "@playwright/test";

import {FRAME_BOOTSTRAP} from "./frame-bootstrap";

const PORT = process.env["VISUAL_PORT"] ?? "4173";
const ORIGIN = `http://127.0.0.1:${PORT}`;
const DIGEST = "a".repeat(64);
const PACKAGE_PREFIX = `/extensions/${DIGEST}/`;
const SDK_SCRIPT = readFileSync(resolve(process.cwd(), "../sdk/dashboard/dist/runtime-extension.js"), "utf8");
const SDK_STYLES = readFileSync(resolve(process.cwd(), "../sdk/dashboard/dist/runtime-extension.css"), "utf8");

const FRAME_CSP = [
    "default-src 'none'",
    `script-src ${ORIGIN}${PACKAGE_PREFIX}`,
    `style-src ${ORIGIN}${PACKAGE_PREFIX} 'unsafe-inline'`,
    `img-src ${ORIGIN}${PACKAGE_PREFIX} data:`,
    `font-src ${ORIGIN}${PACKAGE_PREFIX} data:`,
    "connect-src 'none'",
    "form-action 'none'",
    "base-uri 'none'",
    `frame-ancestors ${ORIGIN}`,
    "sandbox allow-scripts",
].join("; ");

const PACKAGE_HEADERS: Record<string, string> = {
    "Access-Control-Allow-Origin": "*",
    "X-Content-Type-Options": "nosniff",
    "Cache-Control": "public, max-age=31536000, immutable",
    "Content-Security-Policy": FRAME_CSP,
};

const FRAME_HTML = `<!doctype html>
<html>
    <head>
        <meta charset="utf-8">
        <title>Extension part</title>
        <script src="${PACKAGE_PREFIX}__runtime_bootstrap.js"></script>
        <link rel="stylesheet" href="${PACKAGE_PREFIX}runtime-extension.css">
    </head>
    <body>
        <div id="content">Plugin content</div>
        <script type="module" src="${PACKAGE_PREFIX}part.js"></script>
    </body>
</html>`;

const FRAME_SCRIPT = `
import {applyDefaultStyles, connect, ExtensionError} from "${PACKAGE_PREFIX}runtime-extension.js";

const state = {connected: false, themeEvents: [], error: null};
window.__sdk = state;

try {
    applyDefaultStyles();
    const client = await connect();
    window.__client = client;
    state.connected = true;
    state.context = client.context;
    state.theme = client.theme;

    client.onTheme(theme => {
        state.themeEvents.push(theme);
        state.theme = theme;
    });

    window.__callApi = () => client.api("instance.list", {
        parameters: {limit: 2},
        idempotencyKey: "browser-test-1",
    });
    window.__callBackend = () => client.backend("storage.get", {
        params: {key: "demo"},
        signal: AbortSignal.timeout(3000),
    }).then(result => ({ok: true, result}), error => ({
        ok: false,
        code: error instanceof ExtensionError ? error.code : "unknown",
    }));
    window.__toast = (level, message) => client.toast(level, message);
    window.__navigate = path => {
        try {
            client.navigate(path);
            return "sent";
        } catch (error) {
            return error instanceof ExtensionError ? error.code : "unknown";
        }
    };
    window.__resize = height => client.resize(height);
    window.__setContentHeight = height => {
        document.getElementById("content").style.height = height + "px";
    };
} catch (error) {
    state.error = String(error && error.stack || error);
}
`;

const HOST_HTML = `<!doctype html>
<html>
    <head>
        <meta charset="utf-8">
        <title>Extension frame host</title>
    </head>
    <body>
        <p id="parent-secret">Parent secret text</p>
        <div id="mount"></div>
        <script src="/__frame-host.js"></script>
    </body>
</html>`;

const HOST_SCRIPT = `
const PACKAGE_PREFIX = ${JSON.stringify(PACKAGE_PREFIX)};
const host = {
    connected: false,
    messages: [],
    resizes: [],
    navigations: [],
    toasts: [],
    requests: [],
    iframe: null,
    sendTheme(mode, tokens) {
        host.theme.revision += 1;
        const message = {
            v: 1,
            id: crypto.randomUUID(),
            type: "theme.changed",
            mode,
            tokens,
            revision: host.theme.revision,
        };
        host.theme = message;
        host.port.postMessage(message);
    },
};
window.__host = host;

document.cookie = "runtime_session=parent-secret; path=/";
localStorage.setItem("runtime-secret", "parent-local-secret");
sessionStorage.setItem("runtime-secret", "parent-session-secret");

const iframe = document.createElement("iframe");
iframe.sandbox = "allow-scripts";
iframe.referrerPolicy = "no-referrer";
iframe.title = "Server status";
iframe.style.width = "640px";
iframe.style.height = "220px";
host.iframe = iframe;

let pendingChallenge = null;
let started = false;
let loaded = false;

function challengeWhenReady() {
    if (!started || !loaded || pendingChallenge !== null || host.connected) {
        return;
    }

    pendingChallenge = crypto.randomUUID();
    iframe.contentWindow.postMessage({
        v: 1,
        id: crypto.randomUUID(),
        type: "challenge",
        challenge: pendingChallenge,
    }, "*");
}

iframe.addEventListener("load", () => {
    loaded = true;
    challengeWhenReady();
});

window.addEventListener("message", event => {
    if (event.source !== iframe.contentWindow || host.connected) {
        return;
    }

    if (event.data && event.data.type === "start") {
        started = true;
        challengeWhenReady();
        return;
    }

    if (!event.data || event.data.type !== "ready" || pendingChallenge === null
        || event.data.challenge !== pendingChallenge) {
        return;
    }

    pendingChallenge = null;
    host.connected = true;
    const channel = new MessageChannel();
    host.port = channel.port1;
    channel.port1.onmessage = received => {
        const message = received.data;
        host.messages.push(message);

        if (message.type === "resize") {
            host.resizes.push(message.height);
            iframe.style.height = message.height + "px";
        } else if (message.type === "navigate") {
            host.navigations.push(message.path);
        } else if (message.type === "toast") {
            host.toasts.push(message);
        } else if (message.type === "request") {
            host.requests.push(message);
            if (message.operationId === "instance.list") {
                channel.port1.postMessage({
                    v: 1,
                    id: crypto.randomUUID(),
                    type: "response",
                    requestId: message.requestId,
                    ok: true,
                    result: {items: [{id: "instance-1"}]},
                });
            } else {
                channel.port1.postMessage({
                    v: 1,
                    id: crypto.randomUUID(),
                    type: "response",
                    requestId: message.requestId,
                    ok: false,
                    error: {code: "storage_missing", message: "The requested key is not stored.", retryable: false},
                });
            }
        }
    };

    iframe.contentWindow.postMessage(
        {v: 1, id: crypto.randomUUID(), type: "connect"},
        "*",
        [channel.port2],
    );

    channel.port1.postMessage({
        v: 1,
        id: crypto.randomUUID(),
        type: "context",
        workspaceId: "workspace-1",
        scope: {kind: "instance", id: "instance-1", name: "Survival"},
        instance: {id: "instance-1", name: "Survival"},
        activationId: "activation-1",
        packageId: "acme/server-status",
        version: "1.0.0",
        permissions: ["instance.read"],
        locale: "en-AU",
    });

    host.theme = {
        v: 1,
        id: crypto.randomUUID(),
        type: "theme",
        mode: "light",
        tokens: {
            azure: "#007fff",
            ground: "oklch(0.985 0 0)",
            ink: "oklch(0.157 0.004 250)",
            here: "oklch(from var(--azure) 0.5 0.18 h)",
        },
        revision: 1,
    };
    channel.port1.postMessage(host.theme);
});

document.getElementById("mount").append(iframe);
iframe.src = PACKAGE_PREFIX + "index.html";
`;

async function serveHost(page: Page, remoteRequests: string[]): Promise<void> {
    await page.route(`${ORIGIN}/__frame-host.html`, route => route.fulfill({
        status: 200,
        headers: {
            "Content-Type": "text/html; charset=utf-8",
            "Content-Security-Policy": "frame-src 'self'; script-src 'self'",
        },
        body: HOST_HTML,
    }));

    await page.route(`${ORIGIN}/__frame-host.js`, route => route.fulfill({
        status: 200,
        headers: {"Content-Type": "text/javascript; charset=utf-8"},
        body: HOST_SCRIPT,
    }));

    await page.route(url => url.pathname.startsWith(PACKAGE_PREFIX), route => {
        const name: string = new URL(route.request().url()).pathname.slice(PACKAGE_PREFIX.length);

        const files: Readonly<Record<string, {readonly body: string; readonly type: string}>> = {
            "index.html": {body: FRAME_HTML, type: "text/html; charset=utf-8"},
            "__runtime_bootstrap.js": {body: FRAME_BOOTSTRAP, type: "text/javascript; charset=utf-8"},
            "part.js": {body: FRAME_SCRIPT, type: "text/javascript; charset=utf-8"},
            "runtime-extension.js": {body: SDK_SCRIPT, type: "text/javascript; charset=utf-8"},
            "runtime-extension.css": {body: SDK_STYLES, type: "text/css; charset=utf-8"},
        };

        const file = files[name];

        if (file === undefined) {
            return route.fulfill({status: 404, headers: PACKAGE_HEADERS, body: ""});
        }

        return route.fulfill({
            status: 200,
            headers: {...PACKAGE_HEADERS, "Content-Type": file.type},
            body: file.body,
        });
    });

    await page.route(`${ORIGIN}/remote.png`, route => {
        remoteRequests.push(route.request().url());

        return route.fulfill({status: 200, headers: {"Content-Type": "image/png"}, body: ""});
    });
}

async function openHost(page: Page): Promise<Frame> {
    await page.goto(`${ORIGIN}/__frame-host.html`);

    await page.waitForFunction(() => {
        const state = window as unknown as {__sdk?: {connected: boolean; error: string | null}};

        return state.__sdk?.connected === true || state.__sdk?.error !== null;
    });

    const frame: Frame | undefined = page.frames().find(candidate => candidate.url().includes(DIGEST));

    if (frame === undefined) {
        throw new Error("The extension frame did not load.");
    }

    const sdkState = await frame.evaluate(() => {
        const state = window as unknown as {__sdk: {connected: boolean; error: string | null}};

        return state.__sdk;
    });

    expect(sdkState.error).toBeNull();
    expect(sdkState.connected).toBe(true);

    return frame;
}

test("an extension frame is isolated and speaks the bridge through the SDK", async ({page}) => {
    const remoteRequests: string[] = [];
    const externalRequests: string[] = [];

    page.on("request", request => {
        if (request.url().includes("example.invalid")) {
            externalRequests.push(request.url());
        }
    });

    await serveHost(page, remoteRequests);

    const frame: Frame = await openHost(page);

    // The SDK received the context, applied the initial theme and stylesheet.
    const initial = await frame.evaluate(() => {
        const client = (window as unknown as {
            __client: {
                context: {packageId: string; activationId: string; scope: {kind: string}};
                theme: {mode: string; tokens: Record<string, string>; revision: number};
            };
        }).__client;

        return {
            context: client.context,
            theme: client.theme,
            mode: document.documentElement.dataset["theme"],
            ground: document.documentElement.style.getPropertyValue("--ground"),
            font: getComputedStyle(document.body).margin,
            stylesheet: document.head.querySelector("link[data-runtime-extension-styles]") !== null,
        };
    });

    expect(initial.context.packageId).toBe("acme/server-status");
    expect(initial.context.activationId).toBe("activation-1");
    expect(initial.context.scope.kind).toBe("instance");
    expect(initial.theme.mode).toBe("light");
    expect(initial.theme.revision).toBe(1);
    expect(initial.mode).toBe("light");
    expect(initial.ground).toBe("oklch(0.985 0 0)");
    expect(initial.stylesheet).toBe(true);
    expect(initial.font).toBe("0px");

    // A theme change from the dashboard reaches the SDK and updates the custom properties.
    await page.evaluate(() => {
        const host = (window as unknown as {
            __host: {sendTheme: (mode: string, tokens: Record<string, string>) => void};
        }).__host;

        host.sendTheme("dark", {
            azure: "#007fff",
            ground: "oklch(0.135 0.003 250)",
            ink: "oklch(0.955 0.003 250)",
            here: "oklch(from var(--azure) 0.7 0.16 h)",
        });
    });

    await frame.waitForFunction(() => {
        const state = window as unknown as {__sdk: {themeEvents: unknown[]; theme: {mode: string}}};

        return state.__sdk.themeEvents.length >= 1 && state.__sdk.theme.mode === "dark";
    });

    const changed = await frame.evaluate(() => ({
        theme: (window as unknown as {__sdk: {theme: {mode: string; revision: number}}}).__sdk.theme,
        mode: document.documentElement.dataset["theme"],
        ground: document.documentElement.style.getPropertyValue("--ground"),
    }));

    expect(changed.theme).toMatchObject({mode: "dark", revision: 2});
    expect(changed.mode).toBe("dark");
    expect(changed.ground).toBe("oklch(0.135 0.003 250)");

    // Content height changes resize the frame, and explicit sizes stay within the documented bounds.
    await frame.evaluate(() => {
        (window as unknown as {__setContentHeight: (height: number) => void}).__setContentHeight(520);
    });

    await page.waitForFunction(() => {
        const host = (window as unknown as {__host: {iframe: HTMLIFrameElement | null}}).__host;

        return host.iframe?.style.height === "520px";
    });

    // Explicit resize messages are clamped to 120–4,000 pixels. Auto-resize may report content height again
    // afterwards, so the received sizes are what prove the bounds.
    await frame.evaluate(() => (window as unknown as {__resize: (height: number) => void}).__resize(50));

    await page.waitForFunction(() => {
        const host = (window as unknown as {__host: {resizes: readonly number[]}}).__host;

        return host.resizes.includes(120);
    });

    await frame.evaluate(() => (window as unknown as {__resize: (height: number) => void}).__resize(99_999));

    await page.waitForFunction(() => {
        const host = (window as unknown as {__host: {resizes: readonly number[]}}).__host;

        return host.resizes.includes(4_000);
    });

    // Requests travel over the port to the endpoint function and resolve or reject with typed errors.
    const apiResult = await frame.evaluate(() => (window as unknown as {
        __callApi: () => Promise<unknown>;
    }).__callApi());

    expect(apiResult).toEqual({items: [{id: "instance-1"}]});

    const backendResult = await frame.evaluate(() => (window as unknown as {
        __callBackend: () => Promise<unknown>;
    }).__callBackend());

    expect(backendResult).toEqual({ok: false, code: "storage_missing"});

    const requestLog = await page.evaluate(() => {
        const host = (window as unknown as {
            __host: {requests: readonly {operationId?: string; idempotencyKey?: string; method?: string}[]};
        }).__host;

        return host.requests;
    });

    expect(requestLog[0]).toMatchObject({operationId: "instance.list", idempotencyKey: "browser-test-1"});
    expect(requestLog[1]).toMatchObject({method: "storage.get"});

    // Toast and navigation messages arrive, and unsafe navigation is refused before sending.
    const navSafe = await frame.evaluate(() => (window as unknown as {
        __navigate: (path: string) => string;
    }).__navigate("/w/demo/instances?tab=1"));

    const navUnsafe = await frame.evaluate(() => (window as unknown as {
        __navigate: (path: string) => string;
    }).__navigate("//evil.example/path"));

    const navApi = await frame.evaluate(() => (window as unknown as {
        __navigate: (path: string) => string;
    }).__navigate("/api/v1/instances"));

    expect(navSafe).toBe("sent");
    expect(navUnsafe).toBe("invalid_navigation");
    expect(navApi).toBe("invalid_navigation");

    await frame.evaluate(() => (window as unknown as {
        __toast: (level: string, message: string) => void;
    }).__toast("warning", "Check the server status."));

    await page.waitForFunction(() => {
        const host = (window as unknown as {__host: {toasts: unknown[]}}).__host;

        return host.toasts.length === 1;
    });

    const messages = await page.evaluate(() => {
        const host = (window as unknown as {
            __host: {
                navigations: readonly string[];
                toasts: readonly {level: string; message: string}[];
            };
        }).__host;

        return {navigations: host.navigations, toasts: host.toasts};
    });

    expect(messages.navigations).toEqual(["/w/demo/instances?tab=1"]);

    expect(messages.toasts).toEqual([{v: 1, id: expect.any(String), type: "toast", level: "warning",
        message: "Check the server status."}]);

    // The opaque origin cannot read the parent's DOM, cookies or storage.
    const isolation = await frame.evaluate(() => {
        function attempt(operation: () => unknown): unknown {
            try {
                return {ok: true, value: operation()};
            } catch (error) {
                return {ok: false, error: error instanceof DOMException ? error.name : "Error"};
            }
        }

        return {
            parentDom: attempt(() => window.parent.document.getElementById("parent-secret")?.textContent),
            frameElement: attempt(() => window.frameElement),
            cookie: attempt(() => document.cookie),
            local: attempt(() => localStorage.getItem("runtime-secret")),
            session: attempt(() => sessionStorage.getItem("runtime-secret")),
        };
    });

    expect(isolation.parentDom).toEqual({ok: false, error: "SecurityError"});
    expect(isolation.frameElement).toEqual({ok: true, value: null});
    expect(JSON.stringify(isolation.cookie)).not.toContain("parent-secret");
    expect(isolation.local).toEqual({ok: false, error: "SecurityError"});
    expect(isolation.session).toEqual({ok: false, error: "SecurityError"});

    // The frame's policy refuses network fetches, even to its own package files.
    const fetched = await frame.evaluate(async () => {
        try {
            await fetch("/extensions/" + "a".repeat(64) + "/part.js");

            return "allowed";
        } catch (error) {
            return error instanceof Error ? error.name : "Error";
        }
    });

    expect(fetched).not.toBe("allowed");

    // Remote images are refused before any request leaves the frame.
    const imageOutcome = await frame.evaluate(async origin => {
        return await new Promise<string>(resolve => {
            const image = new Image();
            const timer = setTimeout(() => resolve("pending"), 2_000);

            image.onload = () => {
                clearTimeout(timer);
                resolve("loaded");
            };

            image.onerror = () => {
                clearTimeout(timer);
                resolve("blocked");
            };

            image.src = origin + "/remote.png";
        });
    }, ORIGIN);

    expect(imageOutcome).toBe("blocked");
    expect(remoteRequests).toEqual([]);

    // The frame cannot navigate the top window.
    const topNavigation = await frame.evaluate(() => {
        try {
            window.top!.location.href = "https://example.invalid/top";

            return "assigned";
        } catch (error) {
            return error instanceof DOMException ? error.name : "Error";
        }
    });

    expect(page.url()).toBe(`${ORIGIN}/__frame-host.html`);
    expect(topNavigation === "SecurityError" || topNavigation === "assigned").toBe(true);

    // The dashboard's frame-src 'self' stops the frame navigating itself to another origin. Chromium reports the
    // refusal as a CSP console violation and leaves the original document in place.
    const violation = page.waitForEvent("console", {
        predicate: message => message.text().includes("example.invalid") && message.text().includes("frame-src"),
        timeout: 2_000,
    });

    await frame.evaluate(() => {
        try {
            window.location.href = "https://example.invalid/elsewhere";
        } catch {
            // A synchronous refusal still proves the navigation did not happen.
        }
    });

    await violation;

    // Chromium refuses the navigation before any request leaves the dashboard and replaces the frame with its
    // local error page. No document from another origin is ever loaded.
    expect(externalRequests).toEqual([]);

    await expect.poll(
        () => page.frames().some(candidate => candidate.url().startsWith("chrome-error://")),
        {timeout: 2_000},
    ).toBe(true);

    expect(page.frames().some(candidate => candidate.url().includes("example.invalid"))).toBe(false);
    expect(page.url()).toBe(`${ORIGIN}/__frame-host.html`);
});
