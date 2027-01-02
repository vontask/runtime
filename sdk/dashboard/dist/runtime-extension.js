/* Experimental Runtime dashboard SDK, protocol v0alpha1. No compatibility guarantee. */
/**
 * The dashboard bridge protocol, shared by the dashboard host and the extension SDK.
 *
 * Every message is a plain JSON-cloneable object carrying a version and a UUID. Both sides validate every field.
 * The protocol is experimental and carries no compatibility guarantee.
 */
export const PROTOCOL_VERSION = 1;
export const MAX_MESSAGE_BYTES = 65_536;
export const MAX_MESSAGES_PER_SECOND = 60;
export const MAX_REQUESTS_PER_MINUTE = 30;
export const MIN_FRAME_HEIGHT = 120;
export const MAX_FRAME_HEIGHT = 4_000;
export const READY_TIMEOUT_MS = 5_000;
export const MAX_TOAST_LENGTH = 500;
export const MAX_NAVIGATION_LENGTH = 2_048;
export const MAX_REQUEST_ID_LENGTH = 200;
export const MAX_TOKEN_VALUE_LENGTH = 2_048;
export const MAX_ERROR_MESSAGE_LENGTH = 2_000;
/**
 * The design tokens that every version of the SDK knows. The list never grows, because the first versions discard a
 * theme that holds any other name. New tokens belong in `LATER_TOKEN_NAMES`.
 */
export const FIRST_TOKEN_NAMES = [
    "azure",
    "mark",
    "action",
    "action-hover",
    "on-action",
    "ground",
    "sheet",
    "raised",
    "sunk",
    "hover",
    "rule",
    "edge",
    "ink",
    "ink-soft",
    "ink-mute",
    "on-ink",
    "here",
    "here-wash",
    "warn",
    "warn-fill",
    "warn-wash",
    "fail",
    "fail-fill",
    "fail-wash",
    "gain",
    "gain-wash",
    "shade",
    "veil",
    "rail",
    "rail-lift",
    "rail-ink",
    "rail-mute",
    "ansi-red",
    "ansi-green",
    "ansi-yellow",
    "ansi-blue",
    "ansi-magenta",
    "ansi-cyan",
];
/** The design tokens added since. They travel in a message of their own, which earlier versions of the SDK ignore. */
export const LATER_TOKEN_NAMES = ["field", "line", "gain-fill"];
/** The stable design tokens a dashboard sends to an extension. Values are read from the dashboard's root element. */
export const THEME_TOKEN_NAMES = [...FIRST_TOKEN_NAMES, ...LATER_TOKEN_NAMES];
const TOKEN_SET = new Set(THEME_TOKEN_NAMES);
export const SCOPE_KINDS = ["workspace", "group", "application", "instance"];
const SCOPE_KIND_SET = new Set(SCOPE_KINDS);
export const TOAST_LEVELS = ["info", "success", "warning", "error"];
const TOAST_LEVEL_SET = new Set(TOAST_LEVELS);
const UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const PROOF_PATTERN = /^[0-9a-f]{32}$/;
const IDEMPOTENCY_PATTERN = /^[A-Za-z0-9._:-]{1,200}$/;
const BACKEND_METHOD_PATTERN = /^[A-Za-z][A-Za-z0-9_.-]{0,199}$/;
const BACKEND_HTTP_METHOD_PATTERN = /^(?:GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS)$/i;
const BACKEND_PATH_PATTERN = /^\/\S*$/;
function validBackendMethod(value) {
    if (typeof value !== "string" || value.length === 0 || value.length > 200 || hasControlCharacters(value)) {
        return false;
    }
    if (BACKEND_METHOD_PATTERN.test(value) || BACKEND_PATH_PATTERN.test(value)) {
        return true;
    }
    const space = value.indexOf(" ");
    return space > 0 && BACKEND_HTTP_METHOD_PATTERN.test(value.slice(0, space))
        && BACKEND_PATH_PATTERN.test(value.slice(space + 1));
}
const PACKAGE_ID_PATTERN = /^[a-z0-9]+(?:-[a-z0-9]+)*\/[a-z0-9]+(?:-[a-z0-9]+)*$/;
const VERSION_PATTERN = /^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$/;
const ENCODER = new TextEncoder();
/** Whether a string contains C0 or DEL control characters. */
export function hasControlCharacters(value) {
    for (let index = 0; index < value.length; index++) {
        const code = value.charCodeAt(index);
        if (code <= 0x1f || code === 0x7f) {
            return true;
        }
    }
    return false;
}
/**
 * Proves that a handshake belongs to a document whose bootstrap holds the given random start identifier. The
 * algorithm is duplicated in the server-served bootstrap script.
 */
export function frameProof(startId, challenge) {
    const data = ENCODER.encode(`${startId}:${challenge}`);
    const mask = 0xffffffffffffffffn;
    const prime = 0x100000001b3n;
    let first = 0xcbf29ce484222325n;
    let second = 0x84222325cbf29ce4n;
    for (let index = 0; index < data.length; index++) {
        const value = data[index] ?? 0;
        first = ((first ^ BigInt(value)) * prime) & mask;
        second = ((second ^ BigInt((value + 0x9e) & 0xff)) * prime) & mask;
    }
    return first.toString(16).padStart(16, "0") + second.toString(16).padStart(16, "0");
}
/** Builds a fresh message identifier. */
export function createMessageId() {
    const cryptoApi = globalThis.crypto;
    if (cryptoApi !== undefined && typeof cryptoApi.randomUUID === "function") {
        return cryptoApi.randomUUID();
    }
    const bytes = new Uint8Array(16);
    cryptoApi?.getRandomValues(bytes);
    bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x40;
    bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80;
    const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("");
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
/** The UTF-8 size of a message as it would cross the bridge, or Infinity when it cannot be serialised. */
export function messageBytes(message) {
    try {
        const serialised = JSON.stringify(message);
        if (serialised === undefined) {
            return Number.POSITIVE_INFINITY;
        }
        return ENCODER.encode(serialised).byteLength;
    }
    catch {
        return Number.POSITIVE_INFINITY;
    }
}
export function withinMessageLimit(message) {
    return messageBytes(message) <= MAX_MESSAGE_BYTES;
}
export function clampFrameHeight(height) {
    if (!Number.isFinite(height)) {
        return MIN_FRAME_HEIGHT;
    }
    return Math.min(MAX_FRAME_HEIGHT, Math.max(MIN_FRAME_HEIGHT, Math.round(height)));
}
/**
 * Normalises a navigation path to the part after the origin, or returns undefined when it could leave the dashboard.
 *
 * The path must start with one `/`. Repeatedly decoded forms are checked so encoded slashes, backslashes, dot segments
 * and traversal cannot reach `/api`, `/extensions`, a protocol-relative address or another host.
 */
export function normaliseDashboardPath(raw) {
    if (typeof raw !== "string" || raw.length === 0 || raw.length > MAX_NAVIGATION_LENGTH) {
        return undefined;
    }
    if (!raw.startsWith("/") || raw.startsWith("//")) {
        return undefined;
    }
    if (raw.includes("\\") || hasControlCharacters(raw)) {
        return undefined;
    }
    let decoded = raw;
    for (let pass = 0; pass < 4; pass++) {
        let next;
        try {
            next = decodeURIComponent(decoded);
        }
        catch {
            if (pass === 0) {
                return undefined;
            }
            break;
        }
        if (next === decoded) {
            break;
        }
        decoded = next;
    }
    if (decoded.includes("\\") || hasControlCharacters(decoded)) {
        return undefined;
    }
    if (!decoded.startsWith("/") || decoded.startsWith("//")) {
        return undefined;
    }
    let parsed;
    let decodedParsed;
    try {
        parsed = new URL(raw, "https://runtime.invalid");
        decodedParsed = new URL(decoded, "https://runtime.invalid");
    }
    catch {
        return undefined;
    }
    if (parsed.origin !== "https://runtime.invalid" || decodedParsed.origin !== "https://runtime.invalid") {
        return undefined;
    }
    if (parsed.username !== "" || parsed.password !== "" || parsed.host !== "runtime.invalid") {
        return undefined;
    }
    for (const candidate of [parsed.pathname, decodedParsed.pathname]) {
        const lower = candidate.toLowerCase();
        const reserved = lower === "/api"
            || lower.startsWith("/api/")
            || lower === "/extensions"
            || lower.startsWith("/extensions/");
        if (reserved || !candidate.startsWith("/") || candidate.startsWith("//")) {
            return undefined;
        }
    }
    const result = parsed.pathname + parsed.search + parsed.hash;
    if (result.length > MAX_NAVIGATION_LENGTH || !result.startsWith("/") || result.startsWith("//")) {
        return undefined;
    }
    return result;
}
function asRecord(value) {
    if (typeof value !== "object" || value === null || Array.isArray(value)) {
        return undefined;
    }
    return value;
}
function hasOnlyKeys(record, allowed) {
    const keys = Object.keys(record);
    return keys.every(key => allowed.includes(key));
}
function hasOwn(record, key) {
    return Object.prototype.hasOwnProperty.call(record, key);
}
function validText(value, maxLength, optional = false) {
    if (value === undefined && optional) {
        return true;
    }
    return typeof value === "string" && value.length > 0 && value.length <= maxLength
        && !hasControlCharacters(value);
}
function validIdentifier(value) {
    return typeof value === "string" && UUID_PATTERN.test(value);
}
function validErrorFields(record) {
    if (!validText(record["code"], 100) || !validText(record["message"], MAX_ERROR_MESSAGE_LENGTH)) {
        return undefined;
    }
    if (record["retryable"] !== undefined && typeof record["retryable"] !== "boolean") {
        return undefined;
    }
    const error = {
        code: record["code"],
        message: record["message"],
        ...(record["retryable"] === undefined ? {} : { retryable: record["retryable"] }),
    };
    return error;
}
function validError(value) {
    const record = asRecord(value);
    if (record === undefined || !hasOnlyKeys(record, ["code", "message", "retryable"])) {
        return undefined;
    }
    return validErrorFields(record);
}
/** Keeps the tokens this version knows and leaves out all others, which a newer dashboard may send. */
function validThemeTokens(value) {
    const record = asRecord(value);
    if (record === undefined) {
        return undefined;
    }
    const tokens = {};
    for (const [name, token] of Object.entries(record)) {
        if (!TOKEN_SET.has(name)) {
            continue;
        }
        if (typeof token !== "string" || token.length > MAX_TOKEN_VALUE_LENGTH || hasControlCharacters(token)) {
            return undefined;
        }
        tokens[name] = token;
    }
    return tokens;
}
function validRevision(value) {
    return typeof value === "number" && Number.isInteger(value) && value >= 0;
}
function validThemePayload(record) {
    const mode = record["mode"];
    if (mode !== "light" && mode !== "dark") {
        return undefined;
    }
    const tokens = validThemeTokens(record["tokens"]);
    const revision = record["revision"];
    if (tokens === undefined || !validRevision(revision)) {
        return undefined;
    }
    return { mode, tokens, revision };
}
function parseEnvelope(data) {
    if (!withinMessageLimit(data)) {
        return undefined;
    }
    const record = asRecord(data);
    if (record === undefined || record["v"] !== PROTOCOL_VERSION) {
        return undefined;
    }
    if (!validIdentifier(record["id"])) {
        return undefined;
    }
    if (typeof record["type"] !== "string") {
        return undefined;
    }
    return { record, id: record["id"], type: record["type"] };
}
function parseHostMessageUnchecked(data) {
    const envelope = parseEnvelope(data);
    if (envelope === undefined) {
        return undefined;
    }
    const { record, id, type } = envelope;
    const base = { v: PROTOCOL_VERSION, id };
    switch (type) {
        case "connect": {
            if (!hasOnlyKeys(record, ["v", "id", "type"])) {
                return undefined;
            }
            return { ...base, type };
        }
        case "context": {
            if (!hasOnlyKeys(record, [
                "v",
                "id",
                "type",
                "workspaceId",
                "scope",
                "instance",
                "activationId",
                "packageId",
                "version",
                "permissions",
                "locale",
            ])) {
                return undefined;
            }
            if (!validText(record["workspaceId"], 200) || !validText(record["activationId"], 200)) {
                return undefined;
            }
            if (!validText(record["packageId"], 200) || !PACKAGE_ID_PATTERN.test(record["packageId"])) {
                return undefined;
            }
            if (!validText(record["version"], 64) || !VERSION_PATTERN.test(record["version"])) {
                return undefined;
            }
            if (!validText(record["locale"], 35)) {
                return undefined;
            }
            const scope = asRecord(record["scope"]);
            if (scope === undefined || !hasOnlyKeys(scope, ["kind", "id", "name"])) {
                return undefined;
            }
            if (typeof scope["kind"] !== "string" || !SCOPE_KIND_SET.has(scope["kind"])) {
                return undefined;
            }
            if (!validText(scope["id"], 200) || !validText(scope["name"], 500)) {
                return undefined;
            }
            let instance;
            if (record["instance"] !== undefined) {
                const item = asRecord(record["instance"]);
                if (item === undefined || !hasOnlyKeys(item, ["id", "name"])) {
                    return undefined;
                }
                if (!validText(item["id"], 200) || !validText(item["name"], 500)) {
                    return undefined;
                }
                instance = { id: item["id"], name: item["name"] };
            }
            const permissions = record["permissions"];
            if (!Array.isArray(permissions) || permissions.length > 64) {
                return undefined;
            }
            if (!permissions.every(permission => validText(permission, 200))) {
                return undefined;
            }
            const message = {
                ...base,
                type,
                workspaceId: record["workspaceId"],
                scope: { kind: scope["kind"], id: scope["id"], name: scope["name"] },
                ...(instance === undefined ? {} : { instance }),
                activationId: record["activationId"],
                packageId: record["packageId"],
                version: record["version"],
                permissions,
                locale: record["locale"],
            };
            return message;
        }
        case "theme.tokens": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "tokens", "revision"])) {
                return undefined;
            }
            const tokens = validThemeTokens(record["tokens"]);
            const revision = record["revision"];
            if (tokens === undefined || !validRevision(revision)) {
                return undefined;
            }
            return { ...base, type, tokens, revision };
        }
        case "theme":
        case "theme.changed": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "mode", "tokens", "revision"])) {
                return undefined;
            }
            const payload = validThemePayload(record);
            if (payload === undefined) {
                return undefined;
            }
            return { ...base, type, ...payload };
        }
        case "response": {
            if (!validIdentifier(record["requestId"])) {
                return undefined;
            }
            if (record["ok"] === true) {
                const allowed = ["v", "id", "type", "requestId", "ok", "result"];
                if (!hasOnlyKeys(record, allowed) || !hasOwn(record, "result")) {
                    return undefined;
                }
                return { ...base, type, requestId: record["requestId"], ok: true, result: record["result"] };
            }
            if (record["ok"] === false) {
                if (!hasOnlyKeys(record, ["v", "id", "type", "requestId", "ok", "error"])) {
                    return undefined;
                }
                const error = validError(record["error"]);
                if (error === undefined) {
                    return undefined;
                }
                return { ...base, type, requestId: record["requestId"], ok: false, error };
            }
            return undefined;
        }
        case "error": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "code", "message", "retryable"])) {
                return undefined;
            }
            const error = validErrorFields(record);
            if (error === undefined) {
                return undefined;
            }
            return { ...base, type, ...error };
        }
        default:
            return undefined;
    }
}
function parseFrameMessageUnchecked(data) {
    const envelope = parseEnvelope(data);
    if (envelope === undefined) {
        return undefined;
    }
    const { record, id, type } = envelope;
    const base = { v: PROTOCOL_VERSION, id };
    switch (type) {
        case "start": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "startId"]) || !validIdentifier(record["startId"])) {
                return undefined;
            }
            return { ...base, type, startId: record["startId"] };
        }
        case "ready": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "challenge", "proof"])) {
                return undefined;
            }
            if (!validText(record["challenge"], 200)) {
                return undefined;
            }
            if (typeof record["proof"] !== "string" || !PROOF_PATTERN.test(record["proof"])) {
                return undefined;
            }
            return { ...base, type, challenge: record["challenge"], proof: record["proof"] };
        }
        case "resize": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "height"])) {
                return undefined;
            }
            const height = record["height"];
            if (typeof height !== "number" || !Number.isFinite(height) || height <= 0) {
                return undefined;
            }
            return { ...base, type, height };
        }
        case "navigate": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "path"]) || typeof record["path"] !== "string") {
                return undefined;
            }
            const path = normaliseDashboardPath(record["path"]);
            if (path === undefined) {
                return undefined;
            }
            return { ...base, type, path };
        }
        case "toast": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "level", "message"])) {
                return undefined;
            }
            const level = record["level"];
            const message = record["message"];
            if (typeof level !== "string" || !TOAST_LEVEL_SET.has(level)) {
                return undefined;
            }
            if (typeof message !== "string" || message.length === 0
                || message.length > MAX_TOAST_LENGTH || hasControlCharacters(message)) {
                return undefined;
            }
            return { ...base, type, level: level, message };
        }
        case "request": {
            if (!validIdentifier(record["requestId"])) {
                return undefined;
            }
            const baseKeys = ["v", "id", "type", "requestId", "idempotencyKey"];
            const operationKeys = [...baseKeys, "operationId", "parameters", "body"];
            const backendKeys = [...baseKeys, "method", "params"];
            const hasOperation = hasOwn(record, "operationId");
            const hasBackend = hasOwn(record, "method");
            if (hasOperation === hasBackend) {
                return undefined;
            }
            let key;
            if (record["idempotencyKey"] !== undefined) {
                if (typeof record["idempotencyKey"] !== "string"
                    || !IDEMPOTENCY_PATTERN.test(record["idempotencyKey"])) {
                    return undefined;
                }
                key = record["idempotencyKey"];
            }
            if (hasOperation) {
                if (!hasOnlyKeys(record, operationKeys) || !validText(record["operationId"], MAX_REQUEST_ID_LENGTH)) {
                    return undefined;
                }
                if (record["parameters"] !== undefined) {
                    const parameters = asRecord(record["parameters"]);
                    if (parameters === undefined) {
                        return undefined;
                    }
                }
                return {
                    ...base,
                    type,
                    requestId: record["requestId"],
                    ...(key === undefined ? {} : { idempotencyKey: key }),
                    operationId: record["operationId"],
                    ...(record["parameters"] === undefined
                        ? {}
                        : { parameters: record["parameters"] }),
                    ...(hasOwn(record, "body") ? { body: record["body"] } : {}),
                };
            }
            if (!hasOnlyKeys(record, backendKeys)) {
                return undefined;
            }
            if (!validBackendMethod(record["method"])) {
                return undefined;
            }
            return {
                ...base,
                type,
                requestId: record["requestId"],
                ...(key === undefined ? {} : { idempotencyKey: key }),
                method: record["method"],
                ...(hasOwn(record, "params") ? { params: record["params"] } : {}),
            };
        }
        default:
            return undefined;
    }
}
/** Validates a message received by the frame from the dashboard. Never throws on hostile input. */
export function parseHostMessage(data) {
    try {
        return parseHostMessageUnchecked(data);
    }
    catch {
        return undefined;
    }
}
/** Validates a message received by the dashboard from a frame. Never throws on hostile input. */
export function parseFrameMessage(data) {
    try {
        return parseFrameMessageUnchecked(data);
    }
    catch {
        return undefined;
    }
}

/**
 * Experimental dashboard SDK for Runtime extensions, protocol `v0alpha1`.
 *
 * The SDK runs inside a sandboxed frame loaded from `/extensions/<digest>/<path>` and talks to the dashboard only
 * through the message bridge. It is private to this repository, carries no compatibility guarantee and is not
 * published.
 */
/** The single error type thrown by the SDK. `code` is stable enough for programs to branch on. */
export class ExtensionError extends Error {
    name = "ExtensionError";
    code;
    retryable;
    constructor(code, message, options = {}) {
        super(message, options.cause === undefined ? undefined : { cause: options.cause });
        this.code = code;
        this.retryable = options.retryable ?? false;
    }
}
function failureFrom(error) {
    return new ExtensionError(error.code, error.message, { retryable: error.retryable ?? false });
}
function validateToast(level, message) {
    if (!TOAST_LEVELS.includes(level)) {
        throw new ExtensionError("invalid_toast", `Unknown toast level: ${String(level)}.`);
    }
    if (typeof message !== "string" || message.length === 0 || message.length > MAX_TOAST_LENGTH
        || hasControlCharacters(message)) {
        throw new ExtensionError("invalid_toast", `A toast message must be 1 to ${MAX_TOAST_LENGTH} printable characters on one line.`);
    }
}
function validIdempotencyKey(key) {
    return /^[A-Za-z0-9._:-]{1,200}$/.test(key);
}
function readTheme(record) {
    if (record.type === "theme" || record.type === "theme.changed") {
        return { mode: record.mode, tokens: { ...record.tokens }, revision: record.revision };
    }
    return undefined;
}
function applyThemeToDocument(theme) {
    const root = typeof document === "undefined" ? undefined : document.documentElement;
    if (root === undefined) {
        return;
    }
    root.dataset["theme"] = theme.mode;
    root.style.colorScheme = theme.mode;
    for (const name of THEME_TOKEN_NAMES) {
        const value = theme.tokens[name];
        if (value === undefined) {
            root.style.removeProperty(`--${name}`);
        }
        else {
            root.style.setProperty(`--${name}`, value);
        }
    }
}
function measureContentHeight() {
    const body = typeof document === "undefined" ? null : document.body;
    if (body === null) {
        return MIN_FRAME_HEIGHT;
    }
    const bounds = body.getBoundingClientRect().height;
    const height = Math.max(body.scrollHeight, bounds, MIN_FRAME_HEIGHT);
    return Math.min(MAX_FRAME_HEIGHT, Math.ceil(height));
}
/** The default stylesheet shipped beside the built SDK module. Optional: apply it for Runtime's look on plain HTML. */
export const DEFAULT_STYLESHEET_URL = new URL("./runtime-extension.css", import.meta.url).href;
/**
 * Adds the SDK's optional stylesheet that styles plain HTML elements with Runtime's design tokens in both themes.
 * Calling it more than once reuses the same link element.
 */
export function applyDefaultStyles(href = DEFAULT_STYLESHEET_URL) {
    if (typeof document === "undefined" || document.head === null) {
        return undefined;
    }
    const existing = document.head.querySelector("link[data-runtime-extension-styles]");
    if (existing !== null) {
        return existing;
    }
    const link = document.createElement("link");
    link.rel = "stylesheet";
    link.href = href;
    link.dataset["runtimeExtensionStyles"] = "";
    document.head.append(link);
    return link;
}
/**
 * Performs the bridge handshake with the parent dashboard. The server-served bootstrap announces each document and
 * answers the dashboard's challenge; this function resolves once the dashboard has handed over the port and sent
 * the activation context and initial theme.
 */
export function connect(options = {}) {
    const timeoutMs = options.timeoutMs ?? READY_TIMEOUT_MS;
    const autoResize = options.autoResize ?? true;
    return new Promise((resolve, reject) => {
        let settled = false;
        let port;
        let context;
        let themeState;
        let laterTokens;
        let closed = false;
        let timer;
        let frameRequest;
        let lastHeight = 0;
        let resizeObserver;
        const pending = new Map();
        const listeners = new Set();
        function clearTimer() {
            if (timer !== undefined) {
                clearTimeout(timer);
                timer = undefined;
            }
        }
        function finish(error) {
            if (settled) {
                if (error !== undefined && error.code !== "closed") {
                    rejectClients(error);
                }
                return;
            }
            settled = true;
            clearTimer();
            if (error !== undefined) {
                window.removeEventListener("message", onWindowMessage);
                port?.removeEventListener("message", onPortMessage);
                port?.close();
                port = undefined;
                reject(error);
            }
        }
        function rejectClients(error) {
            for (const request of pending.values()) {
                request.release();
                request.reject(error);
            }
            pending.clear();
        }
        function stopClient(closePort) {
            if (closed) {
                return;
            }
            closed = true;
            if (frameRequest !== undefined) {
                cancelAnimationFrame(frameRequest);
                frameRequest = undefined;
            }
            resizeObserver?.disconnect();
            resizeObserver = undefined;
            window.removeEventListener("resize", onWindowResize);
            clearTimer();
            if (closePort) {
                port?.removeEventListener("message", onPortMessage);
                port?.close();
                port = undefined;
            }
            rejectClients(new ExtensionError("closed", "The connection to Runtime is closed."));
            listeners.clear();
        }
        function scheduleResize() {
            if (closed || !autoResize || frameRequest !== undefined) {
                return;
            }
            frameRequest = requestAnimationFrame(() => {
                frameRequest = undefined;
                if (closed) {
                    return;
                }
                const height = clampFrameHeight(measureContentHeight());
                if (height !== lastHeight) {
                    lastHeight = height;
                    sendMessage({
                        v: PROTOCOL_VERSION,
                        id: createMessageId(),
                        type: "resize",
                        height,
                    });
                }
            });
        }
        function onWindowResize() {
            scheduleResize();
        }
        function startAutoResize() {
            if (!autoResize) {
                return;
            }
            window.addEventListener("resize", onWindowResize);
            if (typeof ResizeObserver !== "undefined" && document.body !== null) {
                resizeObserver = new ResizeObserver(scheduleResize);
                resizeObserver.observe(document.body);
            }
            scheduleResize();
        }
        function sendMessage(message) {
            if (port === undefined || closed) {
                return;
            }
            try {
                port.postMessage(message);
            }
            catch {
                // The port closed between the state check and the call. Pending callers observe `closed`.
            }
        }
        function handleResponse(message) {
            const request = pending.get(message.requestId);
            if (request === undefined) {
                return;
            }
            pending.delete(message.requestId);
            request.release();
            if (message.ok) {
                request.resolve(message.result);
            }
            else {
                request.reject(failureFrom(message.error));
            }
        }
        function handleTheme(next) {
            themeState = next;
            applyThemeToDocument(next);
            for (const listener of listeners) {
                try {
                    listener(next);
                }
                catch {
                    // One listener must not stop the others or break the bridge.
                }
            }
        }
        function onPortMessage(event) {
            const message = parseHostMessage(event.data);
            if (message === undefined) {
                return;
            }
            switch (message.type) {
                case "context": {
                    if (context === undefined) {
                        context = {
                            workspaceId: message.workspaceId,
                            scope: { ...message.scope },
                            ...(message.instance === undefined ? {} : { instance: { ...message.instance } }),
                            activationId: message.activationId,
                            packageId: message.packageId,
                            version: message.version,
                            permissions: [...message.permissions],
                            locale: message.locale,
                        };
                    }
                    break;
                }
                case "theme.tokens": {
                    laterTokens = message;
                    break;
                }
                case "theme":
                case "theme.changed": {
                    const next = readTheme(message);
                    if (next !== undefined) {
                        const added = laterTokens?.revision === next.revision ? laterTokens.tokens : {};
                        handleTheme({ ...next, tokens: { ...next.tokens, ...added } });
                    }
                    break;
                }
                case "response": {
                    handleResponse(message);
                    break;
                }
                case "error": {
                    const error = failureFrom(message);
                    if (!settled) {
                        finish(error);
                    }
                    else {
                        rejectClients(error);
                    }
                    break;
                }
                default:
                    break;
            }
            if (!settled && context !== undefined && themeState !== undefined) {
                settled = true;
                clearTimer();
                const client = createClient();
                startAutoResize();
                resolve(client);
            }
            else if (settled && closed) {
                return;
            }
        }
        function createClient() {
            return {
                get context() {
                    return context;
                },
                get theme() {
                    return themeState;
                },
                get connected() {
                    return !closed && port !== undefined;
                },
                onTheme(listener) {
                    listeners.add(listener);
                    return () => {
                        listeners.delete(listener);
                    };
                },
                resize(height) {
                    if (closed) {
                        throw new ExtensionError("closed", "The connection to Runtime is closed.");
                    }
                    if (height !== undefined
                        && (typeof height !== "number" || !Number.isFinite(height) || height <= 0)) {
                        throw new ExtensionError("invalid_resize", "A resize height must be a positive number.");
                    }
                    const target = height === undefined
                        ? measureContentHeight()
                        : clampFrameHeight(height);
                    lastHeight = target;
                    sendMessage({
                        v: PROTOCOL_VERSION,
                        id: createMessageId(),
                        type: "resize",
                        height: target,
                    });
                },
                navigate(path) {
                    const target = normaliseDashboardPath(path);
                    if (target === undefined) {
                        throw new ExtensionError("invalid_navigation", "A navigation path must stay inside Runtime.");
                    }
                    sendMessage({ v: PROTOCOL_VERSION, id: createMessageId(), type: "navigate", path: target });
                },
                toast(level, message) {
                    validateToast(level, message);
                    sendMessage({ v: PROTOCOL_VERSION, id: createMessageId(), type: "toast", level, message });
                },
                api(operationId, requestOptions = {}) {
                    const input = {
                        operationId,
                        ...(requestOptions.parameters === undefined ? {} : { parameters: requestOptions.parameters }),
                        ...(requestOptions.body === undefined ? {} : { body: requestOptions.body }),
                    };
                    return sendRequest(input, requestOptions);
                },
                backend(method, requestOptions = {}) {
                    const input = {
                        method,
                        ...(requestOptions.params === undefined ? {} : { params: requestOptions.params }),
                    };
                    return sendRequest(input, requestOptions);
                },
                request(input, requestOptions = {}) {
                    return sendRequest(input, requestOptions);
                },
                close() {
                    stopClient(true);
                },
            };
        }
        function sendRequest(input, requestOptions) {
            if (closed || port === undefined) {
                return Promise.reject(new ExtensionError("closed", "The connection to Runtime is closed."));
            }
            const activePort = port;
            if (requestOptions.signal?.aborted) {
                return Promise.reject(new ExtensionError("cancelled", "The request was cancelled."));
            }
            const requestId = createMessageId();
            if (requestOptions.idempotencyKey !== undefined && !validIdempotencyKey(requestOptions.idempotencyKey)) {
                return Promise.reject(new ExtensionError("invalid_request", "An idempotency key must be 1 to 200 characters from letters, digits, dot, underscore, "
                    + "colon and hyphen."));
            }
            const message = {
                v: PROTOCOL_VERSION,
                id: createMessageId(),
                type: "request",
                requestId,
                ...(requestOptions.idempotencyKey === undefined
                    ? {}
                    : { idempotencyKey: requestOptions.idempotencyKey }),
                ...input,
            };
            if (!withinMessageLimit(message) || parseFrameMessage(message) === undefined) {
                return Promise.reject(new ExtensionError("invalid_request", "The request is malformed or larger than the 64 KiB bridge limit."));
            }
            return new Promise((resolvePromise, rejectPromise) => {
                let timeout;
                let signal;
                function release() {
                    pending.delete(requestId);
                    if (timeout !== undefined) {
                        clearTimeout(timeout);
                        timeout = undefined;
                    }
                    if (signal !== undefined && abortListener !== undefined) {
                        signal.removeEventListener("abort", abortListener);
                    }
                }
                function onAbort() {
                    release();
                    rejectPromise(new ExtensionError("cancelled", "The request was cancelled."));
                }
                let abortListener;
                const request = {
                    resolve: resolvePromise,
                    reject: rejectPromise,
                    release,
                };
                pending.set(requestId, request);
                if (requestOptions.signal !== undefined) {
                    signal = requestOptions.signal;
                    abortListener = onAbort;
                    signal.addEventListener("abort", onAbort, { once: true });
                }
                if (requestOptions.timeoutMs !== undefined) {
                    timeout = setTimeout(() => {
                        release();
                        rejectPromise(new ExtensionError("timeout", "The request timed out."));
                    }, requestOptions.timeoutMs);
                }
                try {
                    activePort.postMessage(message);
                }
                catch (error) {
                    release();
                    rejectPromise(new ExtensionError("invalid_request", "The request could not be sent.", { cause: error }));
                }
            });
        }
        function onWindowMessage(event) {
            if (event.source !== window.parent) {
                return;
            }
            const message = parseHostMessage(event.data);
            if (message === undefined || message.type !== "connect" || event.ports.length !== 1) {
                return;
            }
            port = event.ports[0];
            if (port === undefined) {
                return;
            }
            window.removeEventListener("message", onWindowMessage);
            port.addEventListener("message", onPortMessage);
            port.start();
        }
        if (!Number.isFinite(timeoutMs) || timeoutMs <= 0) {
            reject(new ExtensionError("invalid_request", "The connect timeout must be a positive number."));
            return;
        }
        timer = setTimeout(() => {
            finish(new ExtensionError("handshake_timeout", "The Runtime dashboard did not hand over the bridge in time."));
        }, timeoutMs);
        window.addEventListener("message", onWindowMessage);
        window.dispatchEvent(new Event("runtime-extension-connect"));
    });
}
