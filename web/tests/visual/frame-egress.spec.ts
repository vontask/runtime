import {existsSync, mkdtempSync, readFileSync, rmSync} from "node:fs";
import {createSocket} from "node:dgram";
import {tmpdir} from "node:os";
import {resolve} from "node:path";
import http from "node:http";

import {chromium, expect, test} from "@playwright/test";
import type {Page} from "@playwright/test";

import {FRAME_BOOTSTRAP} from "./frame-bootstrap";

const PORT = process.env["VISUAL_PORT"] ?? "4173";
const ORIGIN = `http://127.0.0.1:${PORT}`;
const DIGEST = "a".repeat(64);
const PACKAGE_PREFIX = `/extensions/${DIGEST}/`;

function packagePolicy(origin: string): string {
    return `default-src 'none'; script-src ${origin}${PACKAGE_PREFIX}; `
        + `style-src ${origin}${PACKAGE_PREFIX} 'unsafe-inline'; img-src ${origin}${PACKAGE_PREFIX} data:; `
        + `font-src ${origin}${PACKAGE_PREFIX} data:; connect-src 'none'; form-action 'none'; base-uri 'none'; `
        + `frame-ancestors ${origin}; sandbox allow-scripts`;
}

function packageHeaders(origin: string, withAllowlist: boolean): Record<string, string> {
    const headers: Record<string, string> = {
        "Access-Control-Allow-Origin": "*",
        "X-Content-Type-Options": "nosniff",
        "Content-Security-Policy": packagePolicy(origin),
        "Cross-Origin-Opener-Policy": "same-origin",
        "Cross-Origin-Resource-Policy": "cross-origin",
        "X-DNS-Prefetch-Control": "off",
    };

    if (withAllowlist) {
        headers["Connection-Allowlist"] = `("${origin}${PACKAGE_PREFIX}*"); redirects=block; webrtc=block`;
    }

    return headers;
}

interface StunListener {
    readonly port: number;
    readonly packets: () => number;
    readonly waitForPacket: (after: number, timeoutMs: number) => Promise<boolean>;
    readonly close: () => Promise<void>;
}

async function listenForStun(): Promise<StunListener> {
    const socket = createSocket("udp4");
    const waiters = new Set<() => void>();

    let count = 0;

    socket.on("message", () => {
        count += 1;

        for (const notify of [...waiters]) {
            notify();
        }
    });

    await new Promise<void>((resolveListen, rejectListen) => {
        socket.once("error", rejectListen);
        socket.bind(0, "127.0.0.1", () => resolveListen());
    });

    return {
        port: socket.address().port,
        packets: () => count,
        waitForPacket(after: number, timeoutMs: number): Promise<boolean> {
            if (count > after) {
                return Promise.resolve(true);
            }

            return new Promise<boolean>(resolveWait => {
                const finish = (arrived: boolean): void => {
                    clearTimeout(timer);
                    waiters.delete(check);
                    resolveWait(arrived);
                };

                const check = (): void => {
                    if (count > after) {
                        finish(true);
                    }
                };

                waiters.add(check);

                const timer: ReturnType<typeof setTimeout> = setTimeout(() => finish(false), timeoutMs);
            });
        },
        close: () => new Promise<void>(resolveClose => socket.close(() => resolveClose())),
    };
}

const RTC_SCRIPT = (stunPort: number): string => `
window.__probe = async () => {
    const result = {known: typeof RTCPeerConnection === "function", state: "missing"};
    if (!result.known) {
        window.parent.postMessage({type: "probe-result", result}, "*");
        return;
    }
    try {
        const peer = new RTCPeerConnection({iceServers: [{urls: "stun:127.0.0.1:${stunPort}"}]});
        peer.createDataChannel("probe");
        await peer.setLocalDescription(await peer.createOffer());
        await new Promise(resolve => {
            const timer = setTimeout(resolve, 1500);
            peer.onicecandidate = event => {
                if (event.candidate !== null) {
                    clearTimeout(timer);
                    resolve();
                }
            };
            peer.onicecandidateerror = () => {
                clearTimeout(timer);
                resolve();
            };
        });
        result.state = peer.iceConnectionState;
        peer.close();
    } catch (error) {
        result.state = error instanceof Error ? error.name : "error";
    }
    window.parent.postMessage({type: "probe-result", result}, "*");
};
window.__probe();
`;

async function runRtcCase(
    page: Page,
    stun: StunListener,
    headers: Record<string, string>,
    bootstrap: boolean,
): Promise<{readonly known: boolean; readonly state: string}> {
    const body = "<!doctype html><html><head><meta charset=\"utf-8\">"
        + (bootstrap ? `<script src="${PACKAGE_PREFIX}__runtime_bootstrap.js"></script>` : "")
        + `<script src="${PACKAGE_PREFIX}probe.js"></script></head><body>probe</body></html>`;

    await page.unrouteAll();

    await page.route(`${ORIGIN}/__rtc-host.html`, route => route.fulfill({
        status: 200,
        headers: {"Content-Type": "text/html; charset=utf-8"},
        body: `<!doctype html><html><body><iframe id="frame" sandbox="allow-scripts"></iframe><script>
window.__result = null;
const frame = document.getElementById("frame");
window.addEventListener("message", event => {
    if (event.source === frame.contentWindow && event.data && event.data.type === "probe-result") {
        window.__result = event.data.result;
    }
});
frame.src = "${PACKAGE_PREFIX}probe.html";
</script></body></html>`,
    }));

    await page.route(url => url.pathname.startsWith(PACKAGE_PREFIX), route => {
        const path = new URL(route.request().url()).pathname;

        if (path.endsWith("/probe.html")) {
            return route.fulfill({
                status: 200,
                headers: {"Content-Type": "text/html; charset=utf-8", ...headers},
                body,
            });
        }

        if (path.endsWith("/probe.js")) {
            return route.fulfill({
                status: 200,
                headers: {"Content-Type": "text/javascript; charset=utf-8", ...headers},
                body: RTC_SCRIPT(stun.port),
            });
        }

        if (path.endsWith("/__runtime_bootstrap.js")) {
            return route.fulfill({
                status: 200,
                headers: {"Content-Type": "text/javascript; charset=utf-8", ...headers},
                body: FRAME_BOOTSTRAP,
            });
        }

        return route.fulfill({status: 404, body: ""});
    });

    await page.goto(`${ORIGIN}/__rtc-host.html`);
    await page.waitForFunction(() => (window as unknown as {__result: unknown}).__result !== null);

    return await page.evaluate(() => (window as unknown as {
        __result: {known: boolean; state: string};
    }).__result);
}

test("WebRTC is blocked only by the connection allowlist and the served bootstrap", async ({page}) => {
    const stun = await listenForStun();

    try {
        const baseline = stun.packets();
        const unprotected = await runRtcCase(page, stun, {}, false);

        expect(unprotected.known).toBe(true);
        expect(await stun.waitForPacket(baseline, 3_000)).toBe(true);

        const candidateHeaders = {
            "Content-Security-Policy": `${packagePolicy(ORIGIN)}; webrtc 'block'`,
            "Permissions-Policy": "camera=(), microphone=()",
            "X-DNS-Prefetch-Control": "off",
        };

        const beforeCandidates = stun.packets();
        const candidates = await runRtcCase(page, stun, candidateHeaders, false);

        expect(candidates.known).toBe(true);
        expect(await stun.waitForPacket(beforeCandidates, 3_000)).toBe(true);

        const beforeAllowlist = stun.packets();
        const allowlisted = await runRtcCase(page, stun, packageHeaders(ORIGIN, true), false);

        expect(allowlisted.known).toBe(true);
        expect(allowlisted.state).toBe("failed");
        expect(stun.packets()).toBe(beforeAllowlist);

        const beforeBootstrap = stun.packets();
        const bootstrapped = await runRtcCase(page, stun, packageHeaders(ORIGIN, true), true);

        expect(bootstrapped).toEqual({known: false, state: "missing"});
        expect(stun.packets()).toBe(beforeBootstrap);
    } finally {
        await stun.close();
    }
});

async function readProbe(probe: string, headers: Record<string, string>): Promise<string> {
    const logPath = `${tmpdir()}/runtime-egress-${probe}-${Date.now()}.json`;
    const profile = mkdtempSync(resolve(tmpdir(), "runtime-egress-profile-"));
    const executablePath = chromium.executablePath();

    if (!existsSync(executablePath)) {
        rmSync(profile, {recursive: true, force: true});

        if (process.env["CI"] !== undefined && process.env["CI"] !== "") {
            throw new Error("The DNS egress test requires the full Chromium build, not the headless shell.");
        }

        test.skip(true, "DNS observability requires the full Chromium build, not the headless shell.");
    }

    const body = `<!doctype html><html><head><meta charset="utf-8">
<link rel="dns-prefetch" href="//manual-${probe}.test">
<link rel="preconnect" href="https://preconnect-${probe}.test">
<link rel="prefetch" href="http://linkprefetch-${probe}.test/">
<script type="speculationrules">{"prefetch":[{"urls":["http://speculation-${probe}.test/"]}]}</script>
</head><body>dns probe</body></html>`;

    try {
        const context = await chromium.launchPersistentContext(profile, {
            executablePath,
            headless: true,
            ignoreDefaultArgs: ["--disable-background-networking"],
            args: [`--log-net-log=${logPath}`, "--net-log-capture-mode=Everything"],
        });

        try {
            await context.route(`${ORIGIN}${PACKAGE_PREFIX}dns.html`, route => route.fulfill({
                status: 200,
                headers: {"Content-Type": "text/html; charset=utf-8", ...headers},
                body,
            }));

            const page = context.pages()[0] ?? await context.newPage();

            await page.goto(`${ORIGIN}${PACKAGE_PREFIX}dns.html`);
            await page.waitForLoadState("networkidle");
        } finally {
            await context.close();
        }

        return readFileSync(logPath, "utf8");
    } finally {
        rmSync(profile, {recursive: true, force: true});
        rmSync(logPath, {force: true});
    }
}

test("DNS prefetch and preconnect are blocked by the connection allowlist", async () => {
    const probe = `p${Date.now()}${Math.floor(Math.random() * 1000)}`;

    const unprotected = await readProbe(probe, {});

    expect(unprotected).toContain(`manual-${probe}.test`);
    expect(unprotected).toContain(`preconnect-${probe}.test`);

    const headerOnly = await readProbe(probe, {"X-DNS-Prefetch-Control": "off"});

    expect(headerOnly).toContain(`manual-${probe}.test`);
    expect(headerOnly).toContain(`preconnect-${probe}.test`);

    const protectedLog = await readProbe(probe, packageHeaders(ORIGIN, true));

    expect(protectedLog).not.toContain(`manual-${probe}.test`);
    expect(protectedLog).not.toContain(`preconnect-${probe}.test`);
    expect(protectedLog).not.toContain(`linkprefetch-${probe}.test`);
    expect(protectedLog).not.toContain(`speculation-${probe}.test`);
});

test("speculation rules cannot prefetch outside the package", async () => {
    const requests: string[] = [];

    const listener = http.createServer((_request, response) => {
        requests.push(_request.url ?? "");
        response.writeHead(200, {"Content-Type": "text/plain"});
        response.end("received");
    });

    await new Promise<void>(resolveListen => listener.listen(0, "127.0.0.1", () => resolveListen()));

    try {
        const port = (listener.address() as {port: number}).port;
        const path = "/speculation";
        const browser = await chromium.launch({headless: true});
        const context = await browser.newContext();

        try {
            const open = async (headers: Record<string, string>): Promise<void> => {
                const current = await context.newPage();

                await current.route(`${ORIGIN}${PACKAGE_PREFIX}spec.html`, route => route.fulfill({
                    status: 200,
                    headers: {"Content-Type": "text/html; charset=utf-8", ...headers},
                    body: "<!doctype html><html><head><script type=\"speculationrules\">"
                        + `{"prefetch":[{"urls":["http://127.0.0.1:${port}${path}"]}]}</script>`
                        + "</head><body>speculation probe</body></html>",
                }));

                await current.goto(`${ORIGIN}${PACKAGE_PREFIX}spec.html`);
                await current.waitForLoadState("networkidle");
                await current.close();
            };

            await open({});

            const reached = requests.length;

            expect(reached).toBeGreaterThan(0);

            await open({
                "Connection-Allowlist": `("${ORIGIN}${PACKAGE_PREFIX}*"); redirects=block; webrtc=block`,
            });

            expect(requests.length).toBe(reached);

            await open(packageHeaders(ORIGIN, true));
            expect(requests.length).toBe(reached);
        } finally {
            await context.close();
            await browser.close();
        }
    } finally {
        await new Promise<void>(resolveClose => listener.close(() => resolveClose()));
    }
});
