/**
 * Experimental dashboard SDK for Runtime extensions, protocol `v0alpha1`.
 *
 * The SDK runs inside a sandboxed frame loaded from `/extensions/<digest>/<path>` and talks to the dashboard only
 * through the message bridge. It is private to this repository, carries no compatibility guarantee and is not
 * published.
 */

import {
    MAX_FRAME_HEIGHT,
    MAX_TOAST_LENGTH,
    MIN_FRAME_HEIGHT,
    PROTOCOL_VERSION,
    READY_TIMEOUT_MS,
    THEME_TOKEN_NAMES,
    TOAST_LEVELS,
    clampFrameHeight,
    createMessageId,
    hasControlCharacters,
    normaliseDashboardPath,
    parseFrameMessage,
    parseHostMessage,
    withinMessageLimit,
} from "./protocol.ts";
import type {
    ExtensionContext,
    FrameRequestMessage,
    HostToFrameMessage,
    MessageError,
    ResponseMessage,
    ThemeState,
    ToastLevel,
    TokensMessage,
} from "./protocol.ts";

export type {
    ExtensionContext,
    ExtensionInstance,
    ExtensionScope,
    FrameRequestMessage,
    HostToFrameMessage,
    MessageError,
    ScopeKind,
    ThemeMode,
    ThemeState,
    ThemeTokenName,
    ThemeTokens,
    ToastLevel,
} from "./protocol.ts";
export {
    MAX_FRAME_HEIGHT,
    MAX_MESSAGE_BYTES,
    MAX_MESSAGES_PER_SECOND,
    MAX_NAVIGATION_LENGTH,
    MAX_REQUESTS_PER_MINUTE,
    MAX_TOAST_LENGTH,
    MIN_FRAME_HEIGHT,
    PROTOCOL_VERSION,
    READY_TIMEOUT_MS,
    THEME_TOKEN_NAMES,
    TOAST_LEVELS,
    clampFrameHeight,
    createMessageId,
    messageBytes,
    normaliseDashboardPath,
    parseFrameMessage,
    parseHostMessage,
    withinMessageLimit,
} from "./protocol.ts";

/**
 * SDK codes include `handshake_timeout`, `invalid_message`, `invalid_request`, `invalid_navigation`, `invalid_resize`,
 * `invalid_toast`, `not_connected`, `closed`, `cancelled`, `timeout`, `connection_lost`, `host_error` and
 * `request_failed`. Server responses may carry other stable codes.
 */
export type ExtensionErrorCode = string;

export interface ExtensionErrorOptions {
    readonly retryable?: boolean;
    readonly cause?: unknown;
}

/** The single error type thrown by the SDK. `code` is stable enough for programs to branch on. */
export class ExtensionError extends Error {
    public override readonly name = "ExtensionError";
    public readonly code: ExtensionErrorCode;
    public readonly retryable: boolean;

    public constructor(code: ExtensionErrorCode, message: string, options: ExtensionErrorOptions = {}) {
        super(message, options.cause === undefined ? undefined : {cause: options.cause});
        this.code = code;
        this.retryable = options.retryable ?? false;
    }
}

export interface ConnectOptions {
    /** How long to wait for the dashboard to hand over the bridge port. Defaults to 5 seconds. */
    readonly timeoutMs?: number;
    /** Send resize messages whenever the page content changes height. Defaults to true. */
    readonly autoResize?: boolean;
}

export interface RequestOptions {
    /** Cancels the local wait and discards any late answer. The server remains the authority on work. */
    readonly signal?: AbortSignal;
    /** Repeats a state-changing operation safely. Sent to the runtime endpoint as `Idempotency-Key`. */
    readonly idempotencyKey?: string;
    /** Rejects the local wait after this many milliseconds with code `timeout`. */
    readonly timeoutMs?: number;
}

export interface ApiRequestOptions extends RequestOptions {
    /** Parameters passed to the public API operation. */
    readonly parameters?: Readonly<Record<string, unknown>>;
    /** JSON request body passed to the public API operation. */
    readonly body?: unknown;
}

export interface BackendRequestOptions extends RequestOptions {
    /** Sent whole as the JSON request body, or URL-encoded as the query for GET and DELETE. */
    readonly params?: unknown;
}

export type RequestInput =
    | {
        readonly operationId: string;
        readonly parameters?: Readonly<Record<string, unknown>>;
        readonly body?: unknown;
    }
    | {
        readonly method: string;
        readonly params?: unknown;
    };

export interface ExtensionClient {
    /** The workspace, scope, instance and activation that own this frame. */
    readonly context: ExtensionContext;
    /** The current dashboard theme and design tokens. */
    readonly theme: ThemeState;
    /** Whether the bridge is open and usable. */
    readonly connected: boolean;
    /** Registers a listener for theme changes. Returns a disposer. */
    onTheme(listener: (theme: ThemeState) => void): () => void;
    /** Reports a height, or the current content height when omitted. Clamped to 120–4,000 pixels. */
    resize(height?: number): void;
    /** Asks the dashboard to navigate to a path inside itself. Throws `invalid_navigation` for unsafe paths. */
    navigate(path: string): void;
    /** Shows a toast carrying the plugin's identity and the given level. */
    toast(level: ToastLevel, message: string): void;
    /** Calls a Runtime public API operation through the activation's request endpoint. */
    api(operationId: string, options?: ApiRequestOptions): Promise<unknown>;
    /** Calls a method on the plugin's own backend through the activation's request endpoint. */
    backend(method: string, options?: BackendRequestOptions): Promise<unknown>;
    /** Sends a raw operation or backend request and resolves with the result. */
    request(input: RequestInput, options?: RequestOptions): Promise<unknown>;
    /** Closes the port, rejects pending requests with `closed` and stops observing content size. */
    close(): void;
}

interface PendingRequest {
    readonly resolve: (value: unknown) => void;
    readonly reject: (error: ExtensionError) => void;
    readonly release: () => void;
}

function failureFrom(error: MessageError): ExtensionError {
    return new ExtensionError(error.code, error.message, {retryable: error.retryable ?? false});
}

function validateToast(level: ToastLevel, message: string): void {
    if (!TOAST_LEVELS.includes(level)) {
        throw new ExtensionError("invalid_toast", `Unknown toast level: ${String(level)}.`);
    }

    if (typeof message !== "string" || message.length === 0 || message.length > MAX_TOAST_LENGTH
        || hasControlCharacters(message)) {
        throw new ExtensionError(
            "invalid_toast",
            `A toast message must be 1 to ${MAX_TOAST_LENGTH} printable characters on one line.`,
        );
    }
}

function validIdempotencyKey(key: string): boolean {
    return /^[A-Za-z0-9._:-]{1,200}$/.test(key);
}

function readTheme(record: HostToFrameMessage): ThemeState | undefined {
    if (record.type === "theme" || record.type === "theme.changed") {
        return {mode: record.mode, tokens: {...record.tokens}, revision: record.revision};
    }

    return undefined;
}

function applyThemeToDocument(theme: ThemeState): void {
    const root: HTMLElement | undefined = typeof document === "undefined" ? undefined : document.documentElement;

    if (root === undefined) {
        return;
    }

    root.dataset["theme"] = theme.mode;
    root.style.colorScheme = theme.mode;

    for (const name of THEME_TOKEN_NAMES) {
        const value: string | undefined = theme.tokens[name];

        if (value === undefined) {
            root.style.removeProperty(`--${name}`);
        } else {
            root.style.setProperty(`--${name}`, value);
        }
    }
}

function measureContentHeight(): number {
    const body: HTMLElement | null = typeof document === "undefined" ? null : document.body;

    if (body === null) {
        return MIN_FRAME_HEIGHT;
    }

    const bounds: number = body.getBoundingClientRect().height;
    const height: number = Math.max(body.scrollHeight, bounds, MIN_FRAME_HEIGHT);

    return Math.min(MAX_FRAME_HEIGHT, Math.ceil(height));
}

/** The default stylesheet shipped beside the built SDK module. Optional: apply it for Runtime's look on plain HTML. */
export const DEFAULT_STYLESHEET_URL: string = new URL("./runtime-extension.css", import.meta.url).href;

/**
 * Adds the SDK's optional stylesheet that styles plain HTML elements with Runtime's design tokens in both themes.
 * Calling it more than once reuses the same link element.
 */
export function applyDefaultStyles(href: string = DEFAULT_STYLESHEET_URL): HTMLLinkElement | undefined {
    if (typeof document === "undefined" || document.head === null) {
        return undefined;
    }

    const existing: HTMLLinkElement | null = document.head.querySelector(
        "link[data-runtime-extension-styles]",
    );

    if (existing !== null) {
        return existing;
    }

    const link: HTMLLinkElement = document.createElement("link");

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
export function connect(options: ConnectOptions = {}): Promise<ExtensionClient> {
    const timeoutMs: number = options.timeoutMs ?? READY_TIMEOUT_MS;
    const autoResize: boolean = options.autoResize ?? true;

    return new Promise<ExtensionClient>((resolve, reject) => {
        let settled = false;
        let port: MessagePort | undefined;
        let context: ExtensionContext | undefined;
        let themeState: ThemeState | undefined;
        let laterTokens: TokensMessage | undefined;
        let closed = false;
        let timer: ReturnType<typeof setTimeout> | undefined;
        let frameRequest: number | undefined;
        let lastHeight = 0;
        let resizeObserver: ResizeObserver | undefined;

        const pending = new Map<string, PendingRequest>();
        const listeners = new Set<(theme: ThemeState) => void>();

        function clearTimer(): void {
            if (timer !== undefined) {
                clearTimeout(timer);
                timer = undefined;
            }
        }

        function finish(error?: ExtensionError): void {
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

        function rejectClients(error: ExtensionError): void {
            for (const request of pending.values()) {
                request.release();
                request.reject(error);
            }

            pending.clear();
        }

        function stopClient(closePort: boolean): void {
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

        function scheduleResize(): void {
            if (closed || !autoResize || frameRequest !== undefined) {
                return;
            }

            frameRequest = requestAnimationFrame(() => {
                frameRequest = undefined;

                if (closed) {
                    return;
                }

                const height: number = clampFrameHeight(measureContentHeight());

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

        function onWindowResize(): void {
            scheduleResize();
        }

        function startAutoResize(): void {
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

        function sendMessage(message: unknown): void {
            if (port === undefined || closed) {
                return;
            }

            try {
                port.postMessage(message);
            } catch {
                // The port closed between the state check and the call. Pending callers observe `closed`.
            }
        }

        function handleResponse(message: ResponseMessage): void {
            const request: PendingRequest | undefined = pending.get(message.requestId);

            if (request === undefined) {
                return;
            }

            pending.delete(message.requestId);
            request.release();

            if (message.ok) {
                request.resolve(message.result);
            } else {
                request.reject(failureFrom(message.error));
            }
        }

        function handleTheme(next: ThemeState): void {
            themeState = next;
            applyThemeToDocument(next);

            for (const listener of listeners) {
                try {
                    listener(next);
                } catch {
                    // One listener must not stop the others or break the bridge.
                }
            }
        }

        function onPortMessage(event: MessageEvent): void {
            const message: HostToFrameMessage | undefined = parseHostMessage(event.data);

            if (message === undefined) {
                return;
            }

            switch (message.type) {
                case "context": {
                    if (context === undefined) {
                        context = {
                            workspaceId: message.workspaceId,
                            scope: {...message.scope},
                            ...(message.instance === undefined ? {} : {instance: {...message.instance}}),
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
                    const next: ThemeState | undefined = readTheme(message);

                    if (next !== undefined) {
                        const added = laterTokens?.revision === next.revision ? laterTokens.tokens : {};

                        handleTheme({...next, tokens: {...next.tokens, ...added}});
                    }

                    break;
                }
                case "response": {
                    handleResponse(message);

                    break;
                }
                case "error": {
                    const error: ExtensionError = failureFrom(message);

                    if (!settled) {
                        finish(error);
                    } else {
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

                const client: ExtensionClient = createClient();

                startAutoResize();
                resolve(client);
            } else if (settled && closed) {
                return;
            }
        }

        function createClient(): ExtensionClient {
            return {
                get context(): ExtensionContext {
                    return context as ExtensionContext;
                },
                get theme(): ThemeState {
                    return themeState as ThemeState;
                },
                get connected(): boolean {
                    return !closed && port !== undefined;
                },
                onTheme(listener: (theme: ThemeState) => void): () => void {
                    listeners.add(listener);

                    return () => {
                        listeners.delete(listener);
                    };
                },
                resize(height?: number): void {
                    if (closed) {
                        throw new ExtensionError("closed", "The connection to Runtime is closed.");
                    }

                    if (height !== undefined
                        && (typeof height !== "number" || !Number.isFinite(height) || height <= 0)) {
                        throw new ExtensionError("invalid_resize", "A resize height must be a positive number.");
                    }

                    const target: number = height === undefined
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
                navigate(path: string): void {
                    const target: string | undefined = normaliseDashboardPath(path);

                    if (target === undefined) {
                        throw new ExtensionError("invalid_navigation", "A navigation path must stay inside Runtime.");
                    }

                    sendMessage({v: PROTOCOL_VERSION, id: createMessageId(), type: "navigate", path: target});
                },
                toast(level: ToastLevel, message: string): void {
                    validateToast(level, message);
                    sendMessage({v: PROTOCOL_VERSION, id: createMessageId(), type: "toast", level, message});
                },
                api(operationId: string, requestOptions: ApiRequestOptions = {}): Promise<unknown> {
                    const input: RequestInput = {
                        operationId,
                        ...(requestOptions.parameters === undefined ? {} : {parameters: requestOptions.parameters}),
                        ...(requestOptions.body === undefined ? {} : {body: requestOptions.body}),
                    };

                    return sendRequest(input, requestOptions);
                },
                backend(method: string, requestOptions: BackendRequestOptions = {}): Promise<unknown> {
                    const input: RequestInput = {
                        method,
                        ...(requestOptions.params === undefined ? {} : {params: requestOptions.params}),
                    };

                    return sendRequest(input, requestOptions);
                },
                request(input: RequestInput, requestOptions: RequestOptions = {}): Promise<unknown> {
                    return sendRequest(input, requestOptions);
                },
                close(): void {
                    stopClient(true);
                },
            };
        }

        function sendRequest(input: RequestInput, requestOptions: RequestOptions): Promise<unknown> {
            if (closed || port === undefined) {
                return Promise.reject(new ExtensionError("closed", "The connection to Runtime is closed."));
            }

            const activePort: MessagePort = port;

            if (requestOptions.signal?.aborted) {
                return Promise.reject(new ExtensionError("cancelled", "The request was cancelled."));
            }

            const requestId: string = createMessageId();

            if (requestOptions.idempotencyKey !== undefined && !validIdempotencyKey(requestOptions.idempotencyKey)) {
                return Promise.reject(new ExtensionError(
                    "invalid_request",
                    "An idempotency key must be 1 to 200 characters from letters, digits, dot, underscore, "
                        + "colon and hyphen.",
                ));
            }

            const message: FrameRequestMessage = {
                v: PROTOCOL_VERSION,
                id: createMessageId(),
                type: "request",
                requestId,
                ...(requestOptions.idempotencyKey === undefined
                    ? {}
                    : {idempotencyKey: requestOptions.idempotencyKey}),
                ...input,
            };

            if (!withinMessageLimit(message) || parseFrameMessage(message) === undefined) {
                return Promise.reject(new ExtensionError(
                    "invalid_request",
                    "The request is malformed or larger than the 64 KiB bridge limit.",
                ));
            }

            return new Promise<unknown>((resolvePromise, rejectPromise) => {
                let timeout: ReturnType<typeof setTimeout> | undefined;
                let signal: AbortSignal | undefined;

                function release(): void {
                    pending.delete(requestId);

                    if (timeout !== undefined) {
                        clearTimeout(timeout);
                        timeout = undefined;
                    }

                    if (signal !== undefined && abortListener !== undefined) {
                        signal.removeEventListener("abort", abortListener);
                    }
                }

                function onAbort(): void {
                    release();
                    rejectPromise(new ExtensionError("cancelled", "The request was cancelled."));
                }

                let abortListener: (() => void) | undefined;

                const request: PendingRequest = {
                    resolve: resolvePromise,
                    reject: rejectPromise,
                    release,
                };

                pending.set(requestId, request);

                if (requestOptions.signal !== undefined) {
                    signal = requestOptions.signal;
                    abortListener = onAbort;
                    signal.addEventListener("abort", onAbort, {once: true});
                }

                if (requestOptions.timeoutMs !== undefined) {
                    timeout = setTimeout(() => {
                        release();
                        rejectPromise(new ExtensionError("timeout", "The request timed out."));
                    }, requestOptions.timeoutMs);
                }

                try {
                    activePort.postMessage(message);
                } catch (error) {
                    release();

                    rejectPromise(new ExtensionError(
                        "invalid_request",
                        "The request could not be sent.",
                        {cause: error},
                    ));
                }
            });
        }

        function onWindowMessage(event: MessageEvent): void {
            if (event.source !== window.parent) {
                return;
            }

            const message: HostToFrameMessage | undefined = parseHostMessage(event.data);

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
            finish(new ExtensionError(
                "handshake_timeout",
                "The Runtime dashboard did not hand over the bridge in time.",
            ));
        }, timeoutMs);

        window.addEventListener("message", onWindowMessage);
        window.dispatchEvent(new Event("runtime-extension-connect"));
    });
}
