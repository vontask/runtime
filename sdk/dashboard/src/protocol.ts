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
] as const;

/** The design tokens added since. They travel in a message of their own, which earlier versions of the SDK ignore. */
export const LATER_TOKEN_NAMES = ["field", "line", "gain-fill"] as const;

/** The stable design tokens a dashboard sends to an extension. Values are read from the dashboard's root element. */
export const THEME_TOKEN_NAMES = [...FIRST_TOKEN_NAMES, ...LATER_TOKEN_NAMES] as const;

export type ThemeTokenName = (typeof THEME_TOKEN_NAMES)[number];

const TOKEN_SET: ReadonlySet<string> = new Set(THEME_TOKEN_NAMES);

export type ThemeMode = "light" | "dark";

export type ThemeTokens = {
    readonly [Name in ThemeTokenName]?: string;
};

export interface ThemeState {
    readonly mode: ThemeMode;
    readonly tokens: ThemeTokens;
    readonly revision: number;
}

export const SCOPE_KINDS = ["workspace", "group", "application", "instance"] as const;

export type ScopeKind = (typeof SCOPE_KINDS)[number];

const SCOPE_KIND_SET: ReadonlySet<string> = new Set(SCOPE_KINDS);

export interface ExtensionScope {
    readonly kind: ScopeKind;
    readonly id: string;
    readonly name: string;
}

export interface ExtensionInstance {
    readonly id: string;
    readonly name: string;
}

export interface ExtensionContext {
    readonly workspaceId: string;
    readonly scope: ExtensionScope;
    readonly instance?: ExtensionInstance;
    readonly activationId: string;
    readonly packageId: string;
    readonly version: string;
    readonly permissions: readonly string[];
    readonly locale: string;
}

export const TOAST_LEVELS = ["info", "success", "warning", "error"] as const;

export type ToastLevel = (typeof TOAST_LEVELS)[number];

const TOAST_LEVEL_SET: ReadonlySet<string> = new Set(TOAST_LEVELS);

export interface MessageError {
    readonly code: string;
    readonly message: string;
    readonly retryable?: boolean;
}

export interface MessageEnvelope {
    readonly v: number;
    readonly id: string;
}

export interface ConnectMessage extends MessageEnvelope {
    readonly type: "connect";
}

export interface ContextMessage extends ExtensionContext, MessageEnvelope {
    readonly type: "context";
}

export interface ThemeMessage extends ThemeState, MessageEnvelope {
    readonly type: "theme";
}

/** Holds the later tokens of the theme with the same revision, and comes before it. */
export interface TokensMessage extends MessageEnvelope {
    readonly type: "theme.tokens";
    readonly tokens: ThemeTokens;
    readonly revision: number;
}

export interface ThemeChangedMessage extends ThemeState, MessageEnvelope {
    readonly type: "theme.changed";
}

export type ResponseMessage = MessageEnvelope & {
    readonly type: "response";
    readonly requestId: string;
} & (
    | {readonly ok: true; readonly result: unknown}
    | {readonly ok: false; readonly error: MessageError}
);

export interface ErrorMessage extends MessageError, MessageEnvelope {
    readonly type: "error";
}

export type HostToFrameMessage =
    | ConnectMessage
    | ContextMessage
    | TokensMessage
    | ThemeMessage
    | ThemeChangedMessage
    | ResponseMessage
    | ErrorMessage;

export interface FrameStartMessage extends MessageEnvelope {
    readonly type: "start";
    readonly startId: string;
}

export interface ReadyMessage extends MessageEnvelope {
    readonly type: "ready";
    readonly challenge: string;
    readonly proof: string;
}

export interface ResizeMessage extends MessageEnvelope {
    readonly type: "resize";
    readonly height: number;
}

export interface NavigateMessage extends MessageEnvelope {
    readonly type: "navigate";
    readonly path: string;
}

export interface ToastMessage extends MessageEnvelope {
    readonly type: "toast";
    readonly level: ToastLevel;
    readonly message: string;
}

export type FrameRequestMessage = MessageEnvelope & {
    readonly type: "request";
    readonly requestId: string;
    readonly idempotencyKey?: string;
} & (
    | {
        readonly operationId: string;
        readonly parameters?: Readonly<Record<string, unknown>>;
        readonly body?: unknown;
    }
    | {
        readonly method: string;
        readonly params?: unknown;
    }
);

export type FrameToHostMessage =
    | FrameStartMessage
    | ReadyMessage
    | ResizeMessage
    | NavigateMessage
    | ToastMessage
    | FrameRequestMessage;

const UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const PROOF_PATTERN = /^[0-9a-f]{32}$/;
const IDEMPOTENCY_PATTERN = /^[A-Za-z0-9._:-]{1,200}$/;
const BACKEND_METHOD_PATTERN = /^[A-Za-z][A-Za-z0-9_.-]{0,199}$/;
const BACKEND_HTTP_METHOD_PATTERN = /^(?:GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS)$/i;
const BACKEND_PATH_PATTERN = /^\/\S*$/;

function validBackendMethod(value: unknown): value is string {
    if (typeof value !== "string" || value.length === 0 || value.length > 200 || hasControlCharacters(value)) {
        return false;
    }

    if (BACKEND_METHOD_PATTERN.test(value) || BACKEND_PATH_PATTERN.test(value)) {
        return true;
    }

    const space: number = value.indexOf(" ");

    return space > 0 && BACKEND_HTTP_METHOD_PATTERN.test(value.slice(0, space))
        && BACKEND_PATH_PATTERN.test(value.slice(space + 1));
}

const PACKAGE_ID_PATTERN = /^[a-z0-9]+(?:-[a-z0-9]+)*\/[a-z0-9]+(?:-[a-z0-9]+)*$/;
const VERSION_PATTERN = /^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$/;

const ENCODER = new TextEncoder();

type UnknownRecord = Record<string, unknown>;

/** Whether a string contains C0 or DEL control characters. */
export function hasControlCharacters(value: string): boolean {
    for (let index = 0; index < value.length; index++) {
        const code: number = value.charCodeAt(index);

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
export function frameProof(startId: string, challenge: string): string {
    const data: Uint8Array = ENCODER.encode(`${startId}:${challenge}`);
    const mask = 0xffffffffffffffffn;
    const prime = 0x100000001b3n;

    let first = 0xcbf29ce484222325n;
    let second = 0x84222325cbf29ce4n;

    for (let index = 0; index < data.length; index++) {
        const value: number = data[index] ?? 0;

        first = ((first ^ BigInt(value)) * prime) & mask;
        second = ((second ^ BigInt((value + 0x9e) & 0xff)) * prime) & mask;
    }

    return first.toString(16).padStart(16, "0") + second.toString(16).padStart(16, "0");
}

/** Builds a fresh message identifier. */
export function createMessageId(): string {
    const cryptoApi: Crypto | undefined = globalThis.crypto;

    if (cryptoApi !== undefined && typeof cryptoApi.randomUUID === "function") {
        return cryptoApi.randomUUID();
    }

    const bytes: Uint8Array = new Uint8Array(16);

    cryptoApi?.getRandomValues(bytes);

    bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x40;
    bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80;

    const hex: string = Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("");

    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

/** The UTF-8 size of a message as it would cross the bridge, or Infinity when it cannot be serialised. */
export function messageBytes(message: unknown): number {
    try {
        const serialised: string | undefined = JSON.stringify(message);

        if (serialised === undefined) {
            return Number.POSITIVE_INFINITY;
        }

        return ENCODER.encode(serialised).byteLength;
    } catch {
        return Number.POSITIVE_INFINITY;
    }
}

export function withinMessageLimit(message: unknown): boolean {
    return messageBytes(message) <= MAX_MESSAGE_BYTES;
}

export function clampFrameHeight(height: number): number {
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
export function normaliseDashboardPath(raw: string): string | undefined {
    if (typeof raw !== "string" || raw.length === 0 || raw.length > MAX_NAVIGATION_LENGTH) {
        return undefined;
    }

    if (!raw.startsWith("/") || raw.startsWith("//")) {
        return undefined;
    }

    if (raw.includes("\\") || hasControlCharacters(raw)) {
        return undefined;
    }

    let decoded: string = raw;

    for (let pass = 0; pass < 4; pass++) {
        let next: string;

        try {
            next = decodeURIComponent(decoded);
        } catch {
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

    let parsed: URL;
    let decodedParsed: URL;

    try {
        parsed = new URL(raw, "https://runtime.invalid");
        decodedParsed = new URL(decoded, "https://runtime.invalid");
    } catch {
        return undefined;
    }

    if (parsed.origin !== "https://runtime.invalid" || decodedParsed.origin !== "https://runtime.invalid") {
        return undefined;
    }

    if (parsed.username !== "" || parsed.password !== "" || parsed.host !== "runtime.invalid") {
        return undefined;
    }

    for (const candidate of [parsed.pathname, decodedParsed.pathname]) {
        const lower: string = candidate.toLowerCase();

        const reserved: boolean = lower === "/api"
            || lower.startsWith("/api/")
            || lower === "/extensions"
            || lower.startsWith("/extensions/");

        if (reserved || !candidate.startsWith("/") || candidate.startsWith("//")) {
            return undefined;
        }
    }

    const result: string = parsed.pathname + parsed.search + parsed.hash;

    if (result.length > MAX_NAVIGATION_LENGTH || !result.startsWith("/") || result.startsWith("//")) {
        return undefined;
    }

    return result;
}

function asRecord(value: unknown): UnknownRecord | undefined {
    if (typeof value !== "object" || value === null || Array.isArray(value)) {
        return undefined;
    }

    return value as UnknownRecord;
}

function hasOnlyKeys(record: UnknownRecord, allowed: readonly string[]): boolean {
    const keys: readonly string[] = Object.keys(record);

    return keys.every(key => allowed.includes(key));
}

function hasOwn(record: UnknownRecord, key: string): boolean {
    return Object.prototype.hasOwnProperty.call(record, key);
}

function validText(value: unknown, maxLength: number, optional = false): value is string {
    if (value === undefined && optional) {
        return true;
    }

    return typeof value === "string" && value.length > 0 && value.length <= maxLength
        && !hasControlCharacters(value);
}

function validIdentifier(value: unknown): value is string {
    return typeof value === "string" && UUID_PATTERN.test(value);
}

function validErrorFields(record: UnknownRecord): MessageError | undefined {
    if (!validText(record["code"], 100) || !validText(record["message"], MAX_ERROR_MESSAGE_LENGTH)) {
        return undefined;
    }

    if (record["retryable"] !== undefined && typeof record["retryable"] !== "boolean") {
        return undefined;
    }

    const error: MessageError = {
        code: record["code"],
        message: record["message"],
        ...(record["retryable"] === undefined ? {} : {retryable: record["retryable"]}),
    };

    return error;
}

function validError(value: unknown): MessageError | undefined {
    const record: UnknownRecord | undefined = asRecord(value);

    if (record === undefined || !hasOnlyKeys(record, ["code", "message", "retryable"])) {
        return undefined;
    }

    return validErrorFields(record);
}

/** Keeps the tokens this version knows and leaves out all others, which a newer dashboard may send. */
function validThemeTokens(value: unknown): ThemeTokens | undefined {
    const record: UnknownRecord | undefined = asRecord(value);

    if (record === undefined) {
        return undefined;
    }

    const tokens: Record<string, string> = {};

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

function validRevision(value: unknown): value is number {
    return typeof value === "number" && Number.isInteger(value) && value >= 0;
}

function validThemePayload(record: UnknownRecord): ThemeState | undefined {
    const mode: unknown = record["mode"];

    if (mode !== "light" && mode !== "dark") {
        return undefined;
    }

    const tokens: ThemeTokens | undefined = validThemeTokens(record["tokens"]);
    const revision: unknown = record["revision"];

    if (tokens === undefined || !validRevision(revision)) {
        return undefined;
    }

    return {mode, tokens, revision};
}

function parseEnvelope(data: unknown): {readonly record: UnknownRecord; readonly id: string; readonly type: string}
    | undefined {
    if (!withinMessageLimit(data)) {
        return undefined;
    }

    const record: UnknownRecord | undefined = asRecord(data);

    if (record === undefined || record["v"] !== PROTOCOL_VERSION) {
        return undefined;
    }

    if (!validIdentifier(record["id"])) {
        return undefined;
    }

    if (typeof record["type"] !== "string") {
        return undefined;
    }

    return {record, id: record["id"], type: record["type"]};
}

function parseHostMessageUnchecked(data: unknown): HostToFrameMessage | undefined {
    const envelope = parseEnvelope(data);

    if (envelope === undefined) {
        return undefined;
    }

    const {record, id, type} = envelope;
    const base = {v: PROTOCOL_VERSION, id};

    switch (type) {
        case "connect": {
            if (!hasOnlyKeys(record, ["v", "id", "type"])) {
                return undefined;
            }

            return {...base, type};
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

            const scope: UnknownRecord | undefined = asRecord(record["scope"]);

            if (scope === undefined || !hasOnlyKeys(scope, ["kind", "id", "name"])) {
                return undefined;
            }

            if (typeof scope["kind"] !== "string" || !SCOPE_KIND_SET.has(scope["kind"])) {
                return undefined;
            }

            if (!validText(scope["id"], 200) || !validText(scope["name"], 500)) {
                return undefined;
            }

            let instance: ExtensionInstance | undefined;

            if (record["instance"] !== undefined) {
                const item: UnknownRecord | undefined = asRecord(record["instance"]);

                if (item === undefined || !hasOnlyKeys(item, ["id", "name"])) {
                    return undefined;
                }

                if (!validText(item["id"], 200) || !validText(item["name"], 500)) {
                    return undefined;
                }

                instance = {id: item["id"], name: item["name"]};
            }

            const permissions: unknown = record["permissions"];

            if (!Array.isArray(permissions) || permissions.length > 64) {
                return undefined;
            }

            if (!permissions.every(permission => validText(permission, 200))) {
                return undefined;
            }

            const message: ContextMessage = {
                ...base,
                type,
                workspaceId: record["workspaceId"],
                scope: {kind: scope["kind"] as ScopeKind, id: scope["id"], name: scope["name"]},
                ...(instance === undefined ? {} : {instance}),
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

            const tokens: ThemeTokens | undefined = validThemeTokens(record["tokens"]);
            const revision: unknown = record["revision"];

            if (tokens === undefined || !validRevision(revision)) {
                return undefined;
            }

            return {...base, type, tokens, revision};
        }
        case "theme":
        case "theme.changed": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "mode", "tokens", "revision"])) {
                return undefined;
            }

            const payload: ThemeState | undefined = validThemePayload(record);

            if (payload === undefined) {
                return undefined;
            }

            return {...base, type, ...payload};
        }
        case "response": {
            if (!validIdentifier(record["requestId"])) {
                return undefined;
            }

            if (record["ok"] === true) {
                const allowed: readonly string[] = ["v", "id", "type", "requestId", "ok", "result"];

                if (!hasOnlyKeys(record, allowed) || !hasOwn(record, "result")) {
                    return undefined;
                }

                return {...base, type, requestId: record["requestId"], ok: true, result: record["result"]};
            }

            if (record["ok"] === false) {
                if (!hasOnlyKeys(record, ["v", "id", "type", "requestId", "ok", "error"])) {
                    return undefined;
                }

                const error: MessageError | undefined = validError(record["error"]);

                if (error === undefined) {
                    return undefined;
                }

                return {...base, type, requestId: record["requestId"], ok: false, error};
            }

            return undefined;
        }
        case "error": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "code", "message", "retryable"])) {
                return undefined;
            }

            const error: MessageError | undefined = validErrorFields(record);

            if (error === undefined) {
                return undefined;
            }

            return {...base, type, ...error};
        }
        default:
            return undefined;
    }
}

function parseFrameMessageUnchecked(data: unknown): FrameToHostMessage | undefined {
    const envelope = parseEnvelope(data);

    if (envelope === undefined) {
        return undefined;
    }

    const {record, id, type} = envelope;
    const base = {v: PROTOCOL_VERSION, id};

    switch (type) {
        case "start": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "startId"]) || !validIdentifier(record["startId"])) {
                return undefined;
            }

            return {...base, type, startId: record["startId"]};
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

            return {...base, type, challenge: record["challenge"], proof: record["proof"]};
        }
        case "resize": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "height"])) {
                return undefined;
            }

            const height: unknown = record["height"];

            if (typeof height !== "number" || !Number.isFinite(height) || height <= 0) {
                return undefined;
            }

            return {...base, type, height};
        }
        case "navigate": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "path"]) || typeof record["path"] !== "string") {
                return undefined;
            }

            const path: string | undefined = normaliseDashboardPath(record["path"]);

            if (path === undefined) {
                return undefined;
            }

            return {...base, type, path};
        }
        case "toast": {
            if (!hasOnlyKeys(record, ["v", "id", "type", "level", "message"])) {
                return undefined;
            }

            const level: unknown = record["level"];
            const message: unknown = record["message"];

            if (typeof level !== "string" || !TOAST_LEVEL_SET.has(level)) {
                return undefined;
            }

            if (typeof message !== "string" || message.length === 0
                || message.length > MAX_TOAST_LENGTH || hasControlCharacters(message)) {
                return undefined;
            }

            return {...base, type, level: level as ToastLevel, message};
        }
        case "request": {
            if (!validIdentifier(record["requestId"])) {
                return undefined;
            }

            const baseKeys: readonly string[] = ["v", "id", "type", "requestId", "idempotencyKey"];
            const operationKeys: readonly string[] = [...baseKeys, "operationId", "parameters", "body"];
            const backendKeys: readonly string[] = [...baseKeys, "method", "params"];
            const hasOperation: boolean = hasOwn(record, "operationId");
            const hasBackend: boolean = hasOwn(record, "method");

            if (hasOperation === hasBackend) {
                return undefined;
            }

            let key: string | undefined;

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
                    const parameters: UnknownRecord | undefined = asRecord(record["parameters"]);

                    if (parameters === undefined) {
                        return undefined;
                    }
                }

                return {
                    ...base,
                    type,
                    requestId: record["requestId"],
                    ...(key === undefined ? {} : {idempotencyKey: key}),
                    operationId: record["operationId"],
                    ...(record["parameters"] === undefined
                        ? {}
                        : {parameters: record["parameters"] as Readonly<Record<string, unknown>>}),
                    ...(hasOwn(record, "body") ? {body: record["body"]} : {}),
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
                ...(key === undefined ? {} : {idempotencyKey: key}),
                method: record["method"],
                ...(hasOwn(record, "params") ? {params: record["params"]} : {}),
            };
        }
        default:
            return undefined;
    }
}

/** Validates a message received by the frame from the dashboard. Never throws on hostile input. */
export function parseHostMessage(data: unknown): HostToFrameMessage | undefined {
    try {
        return parseHostMessageUnchecked(data);
    } catch {
        return undefined;
    }
}

/** Validates a message received by the dashboard from a frame. Never throws on hostile input. */
export function parseFrameMessage(data: unknown): FrameToHostMessage | undefined {
    try {
        return parseFrameMessageUnchecked(data);
    } catch {
        return undefined;
    }
}
