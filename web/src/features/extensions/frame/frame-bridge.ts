import {
    LATER_TOKEN_NAMES,
    MAX_MESSAGES_PER_SECOND,
    MAX_REQUESTS_PER_MINUTE,
    PROTOCOL_VERSION,
    READY_TIMEOUT_MS,
    TOAST_LEVELS,
    clampFrameHeight,
    createMessageId,
    frameProof,
    parseFrameMessage,
} from "../../../../../sdk/dashboard/src/protocol";
import type {
    ContextMessage,
    ExtensionContext,
    FrameRequestMessage,
    FrameToHostMessage,
    MessageError,
    ResponseMessage,
    ThemeMessage,
    ThemeState,
    ThemeChangedMessage,
    ToastLevel,
    TokensMessage,
} from "../../../../../sdk/dashboard/src/protocol";

import type {FrameRequest, FrameRequestHandler, FrameReply} from "./frame-request";
import {subscribeTheme} from "./theme-tokens";

export type FrameFailureCode = "ready_timeout" | "connection_lost" | "frame_navigated";

export interface FrameFailure {
    readonly code: FrameFailureCode;
    readonly message: string;
}

export interface FrameBridgeOptions {
    readonly context: ExtensionContext;
    readonly request: FrameRequestHandler;
    readonly onReady: () => void;
    readonly onResize: (height: number) => void;
    readonly onNavigate: (path: string) => void;
    readonly onToast: (level: ToastLevel, text: string) => void;
    readonly onFailure: (failure: FrameFailure) => void;
}

const WINDOW_MESSAGE_WINDOW_MS = 1_000;
const REQUEST_WINDOW_MS = 60_000;

function requestFailure(error: unknown): MessageError {
    if (typeof error === "object" && error !== null) {
        const record = error as {readonly code?: unknown; readonly message?: unknown; readonly retryable?: unknown};

        if (typeof record.code === "string" && record.code.length > 0 && record.code.length <= 100
            && typeof record.message === "string" && record.message.length > 0
            && record.message.length <= 2_000) {
            return {
                code: record.code,
                message: record.message,
                ...(typeof record.retryable === "boolean" ? {retryable: record.retryable} : {}),
            };
        }
    }

    return {code: "request_failed", message: "The request failed."};
}

function safeReplyError(reply: Extract<FrameReply, {readonly ok: false}>): MessageError {
    const error: MessageError = reply.error;

    if (typeof error.code !== "string" || error.code.length === 0 || error.code.length > 100
        || typeof error.message !== "string" || error.message.length === 0 || error.message.length > 2_000) {
        return {code: "request_failed", message: "The request failed."};
    }

    return {
        code: error.code,
        message: error.message,
        ...(typeof error.retryable === "boolean" ? {retryable: error.retryable} : {}),
    };
}

/**
 * The dashboard side of one sandboxed frame. It accepts a single ready handshake from that frame's contentWindow,
 * transfers one MessagePort, and thereafter reads only that port.
 */
export class FrameBridge {
    private readonly iframe: HTMLIFrameElement;
    private readonly options: FrameBridgeOptions;
    private active = false;
    private connected = false;
    private loaded = false;
    private startId: string | undefined;
    private challenge: string | undefined;
    private port: MessagePort | undefined;
    private readyTimer: ReturnType<typeof setTimeout> | undefined;
    private unsubscribeTheme: (() => void) | undefined;
    private latestTheme: ThemeState | undefined;
    private messageTimes: number[] = [];
    private requestTimes: number[] = [];
    private readonly pending = new Map<string, AbortController>();

    public constructor(iframe: HTMLIFrameElement, options: FrameBridgeOptions) {
        this.iframe = iframe;
        this.options = options;
    }

    public start(src: string): void {
        if (this.active) {
            return;
        }

        this.active = true;
        window.addEventListener("message", this.handleWindowMessage);
        this.iframe.addEventListener("load", this.handleFrameLoad);

        this.unsubscribeTheme = subscribeTheme(theme => {
            this.handleTheme(theme);
        });

        this.readyTimer = setTimeout(() => {
            this.fail("ready_timeout", "The plugin frame did not report ready in time.");
        }, READY_TIMEOUT_MS);

        // The listeners are in place before navigation begins, so a fast frame cannot outrun the handshake.
        this.iframe.src = src;
    }

    public close(): void {
        if (!this.active) {
            return;
        }

        this.cleanup();
    }

    private cleanup(): void {
        this.active = false;
        this.connected = false;
        this.loaded = false;
        this.startId = undefined;
        this.challenge = undefined;

        if (this.readyTimer !== undefined) {
            clearTimeout(this.readyTimer);
            this.readyTimer = undefined;
        }

        window.removeEventListener("message", this.handleWindowMessage);
        this.iframe.removeEventListener("load", this.handleFrameLoad);

        this.unsubscribeTheme?.();
        this.unsubscribeTheme = undefined;

        if (this.port !== undefined) {
            this.port.onmessage = null;
            this.port.onmessageerror = null;
            this.port.close();
            this.port = undefined;
        }

        for (const controller of this.pending.values()) {
            controller.abort();
        }

        this.pending.clear();
    }

    private fail(code: FrameFailureCode, message: string): void {
        if (!this.active) {
            return;
        }

        this.cleanup();
        this.options.onFailure({code, message});
    }

    private handleFrameLoad = (): void => {
        if (!this.active) {
            return;
        }

        if (this.loaded) {
            this.fail("frame_navigated", "The plugin frame navigated to another page.");

            return;
        }

        this.loaded = true;
        this.issueChallenge();
    };

    private issueChallenge(): void {
        if (!this.active || !this.loaded || this.startId === undefined || this.challenge !== undefined) {
            return;
        }

        const target: Window | null = this.iframe.contentWindow;

        if (target === null) {
            this.fail("connection_lost", "The plugin frame closed before the bridge opened.");

            return;
        }

        const challenge: string = createMessageId();

        this.challenge = challenge;

        try {
            target.postMessage({v: PROTOCOL_VERSION, id: createMessageId(), type: "challenge", challenge}, "*");
        } catch {
            this.fail("connection_lost", "The bridge could not challenge the plugin frame.");
        }
    }

    private handleStart(startId: string): void {
        if (this.startId !== undefined) {
            this.fail("frame_navigated", "The plugin frame navigated to another page.");

            return;
        }

        this.startId = startId;
        this.issueChallenge();
    }

    private handleWindowMessage = (event: MessageEvent): void => {
        if (!this.active || event.source !== this.iframe.contentWindow) {
            return;
        }

        const message: FrameToHostMessage | undefined = parseFrameMessage(event.data);

        if (message === undefined) {
            return;
        }

        if (message.type === "start") {
            this.handleStart(message.startId);

            return;
        }

        if (this.connected || !this.loaded || this.challenge === undefined || message.type !== "ready"
            || message.challenge !== this.challenge || this.startId === undefined
            || message.proof !== frameProof(this.startId, this.challenge)) {
            return;
        }

        this.connected = true;

        if (this.readyTimer !== undefined) {
            clearTimeout(this.readyTimer);
            this.readyTimer = undefined;
        }

        const target: Window | null = this.iframe.contentWindow;

        if (target === null) {
            this.fail("connection_lost", "The plugin frame closed before the bridge opened.");

            return;
        }

        const channel: MessageChannel = new MessageChannel();

        this.port = channel.port1;
        this.port.onmessage = this.handlePortMessage;

        this.port.onmessageerror = () => {
            this.fail("connection_lost", "The plugin frame sent a message that could not be read.");
        };

        this.port.start();

        try {
            target.postMessage({v: PROTOCOL_VERSION, id: createMessageId(), type: "connect"}, "*", [channel.port2]);
        } catch {
            this.fail("connection_lost", "The bridge could not be handed to the plugin frame.");

            return;
        }

        const context: ExtensionContext = this.options.context;

        const contextMessage: ContextMessage = {
            v: PROTOCOL_VERSION,
            id: createMessageId(),
            type: "context",
            workspaceId: context.workspaceId,
            scope: {...context.scope},
            ...(context.instance === undefined ? {} : {instance: {...context.instance}}),
            activationId: context.activationId,
            packageId: context.packageId,
            version: context.version,
            permissions: [...context.permissions],
            locale: context.locale,
        };

        this.sendPort(contextMessage);

        if (this.latestTheme !== undefined) {
            this.sendTheme("theme", this.latestTheme);
        }

        this.options.onReady();
    };

    private handleTheme(theme: ThemeState): void {
        this.latestTheme = theme;

        if (!this.active || !this.connected) {
            return;
        }

        this.sendTheme("theme.changed", theme);
    }

    /**
     * Sends the later tokens before the theme they belong to. An earlier SDK discards a whole theme that holds a name
     * it does not know, but ignores a message of a type it does not know.
     */
    private sendTheme(type: "theme" | "theme.changed", {mode, tokens, revision}: ThemeState): void {
        const first: Record<string, string> = {...tokens};
        const later: Record<string, string> = {};

        for (const name of LATER_TOKEN_NAMES) {
            const value: string | undefined = tokens[name];

            if (value !== undefined) {
                later[name] = value;
            }

            delete first[name];
        }

        if (Object.keys(later).length > 0) {
            this.sendPort({v: PROTOCOL_VERSION, id: createMessageId(), type: "theme.tokens", tokens: later, revision});
        }

        this.sendPort({v: PROTOCOL_VERSION, id: createMessageId(), type, mode, tokens: first, revision});
    }

    private sendPort(
        message: ContextMessage | TokensMessage | ThemeMessage | ThemeChangedMessage | ResponseMessage,
    ): void {
        if (!this.active || this.port === undefined) {
            return;
        }

        try {
            this.port.postMessage(message);
        } catch {
            this.fail("connection_lost", "The bridge could not send a message to the plugin frame.");
        }
    }

    private withinMessageRate(now: number): boolean {
        this.messageTimes = this.messageTimes.filter(time => now - time < WINDOW_MESSAGE_WINDOW_MS);

        if (this.messageTimes.length >= MAX_MESSAGES_PER_SECOND) {
            return false;
        }

        this.messageTimes.push(now);

        return true;
    }

    private withinRequestRate(now: number): boolean {
        this.requestTimes = this.requestTimes.filter(time => now - time < REQUEST_WINDOW_MS);

        if (this.requestTimes.length >= MAX_REQUESTS_PER_MINUTE) {
            return false;
        }

        this.requestTimes.push(now);

        return true;
    }

    private handlePortMessage = (event: MessageEvent): void => {
        if (!this.active) {
            return;
        }

        const message: FrameToHostMessage | undefined = parseFrameMessage(event.data);

        if (message === undefined) {
            return;
        }

        const now: number = Date.now();

        if (!this.withinMessageRate(now)) {
            if (message.type === "request") {
                this.sendResponse(message.requestId, {
                    ok: false,
                    error: {code: "rate_limited", message: "The plugin sent too many messages.", retryable: true},
                });
            }

            return;
        }

        switch (message.type) {
            case "ready": {
                break;
            }
            case "resize": {
                const height: number = clampFrameHeight(message.height);

                this.options.onResize(height);

                break;
            }
            case "navigate": {
                this.options.onNavigate(message.path);

                break;
            }
            case "toast": {
                if (TOAST_LEVELS.includes(message.level)) {
                    this.options.onToast(message.level, `Plugin ${this.options.context.packageId}: ${message.message}`);
                }

                break;
            }
            case "request": {
                this.handleRequest(message, now);

                break;
            }
            default: {
                break;
            }
        }
    };

    private handleRequest(message: FrameRequestMessage, now: number): void {
        if (this.pending.has(message.requestId)) {
            this.sendResponse(message.requestId, {
                ok: false,
                error: {code: "invalid_request", message: "A request with this identifier is already pending."},
            });

            return;
        }

        if (!this.withinRequestRate(now)) {
            this.sendResponse(message.requestId, {
                ok: false,
                error: {code: "rate_limited", message: "The plugin made too many requests.", retryable: true},
            });

            return;
        }

        const context: ExtensionContext = this.options.context;

        const request: FrameRequest = "operationId" in message
            ? {
                workspaceId: context.workspaceId,
                activationId: context.activationId,
                ...(message.idempotencyKey === undefined ? {} : {idempotencyKey: message.idempotencyKey}),
                operationId: message.operationId,
                ...(message.parameters === undefined ? {} : {parameters: message.parameters}),
                ...(Object.prototype.hasOwnProperty.call(message, "body") ? {body: message.body} : {}),
            }
            : {
                workspaceId: context.workspaceId,
                activationId: context.activationId,
                ...(message.idempotencyKey === undefined ? {} : {idempotencyKey: message.idempotencyKey}),
                method: message.method,
                ...(Object.prototype.hasOwnProperty.call(message, "params") ? {params: message.params} : {}),
            };

        const controller: AbortController = new AbortController();

        this.pending.set(message.requestId, controller);

        Promise.resolve()
            .then(() => this.options.request(request, controller.signal))
            .then((reply: FrameReply) => {
                if (!this.active || !this.pending.has(message.requestId)) {
                    return;
                }

                this.pending.delete(message.requestId);

                if (reply.ok) {
                    this.sendResponse(message.requestId, {ok: true, result: reply.result});
                } else {
                    this.sendResponse(message.requestId, {ok: false, error: safeReplyError(reply)});
                }
            })
            .catch((error: unknown) => {
                if (!this.active || !this.pending.has(message.requestId)) {
                    return;
                }

                this.pending.delete(message.requestId);
                this.sendResponse(message.requestId, {ok: false, error: requestFailure(error)});
            });
    }

    private sendResponse(
        requestId: string,
        outcome: {readonly ok: true; readonly result: unknown} | {readonly ok: false; readonly error: MessageError},
    ): void {
        const response: ResponseMessage = outcome.ok
            ? {
                v: PROTOCOL_VERSION,
                id: createMessageId(),
                type: "response",
                requestId,
                ok: true,
                result: outcome.result,
            }
            : {
                v: PROTOCOL_VERSION,
                id: createMessageId(),
                type: "response",
                requestId,
                ok: false,
                error: outcome.error,
            };

        this.sendPort(response);
    }
}
