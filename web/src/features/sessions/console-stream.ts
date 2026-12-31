import {ApiError, api, unwrap, type Schema} from "@/api/client";
import {createParser, type FeedMessage} from "@/api/feed";

export type StreamState =
    | {readonly kind: "connecting"}
    | {readonly kind: "live"}
    /** The connection failed in a way that passes. It is opened again by itself. */
    | {readonly kind: "waiting"; readonly error: ApiError}
    /** Opening it again would give the same answer until something else changes. */
    | {readonly kind: "closed"; readonly error: ApiError};

interface StreamOptions {
    readonly workspaceId: string;
    readonly instanceId: string;
    /** Continues from this position instead of starting with the newest lines. */
    readonly position?: number | undefined;
    readonly tail: number;
    readonly onOutput: (output: Schema<"ConsoleOutput">) => void;
    readonly onState: (state: StreamState) => void;
}

const RETRY_CEILING = 30_000;

/** The server sends something at least every 15 seconds. */
const SILENCE_LIMIT = 45_000;

/** A connection that lasted this long was a good one, so the next attempt is made soon. */
const PROVEN_AGE = 10_000;

const TRANSIENT: ReadonlySet<string> = new Set([
    "agent_unreachable",
    "channel_elsewhere",
    "rate_limited",
    "server_stopping",
    "session_ended",
    "session_failed",
    "session_lost",
    "session_stalled",
    "session_unverified",
    "unreachable",
]);

function passes({code, status}: ApiError): boolean {
    return TRANSIENT.has(code) || status >= 500;
}

/**
 * Follows an instance's output and continues after an interruption where it stopped. It reads with `fetch`, because
 * `EventSource` hides why a request was refused and reconnects after refusals that will not change.
 */
export function followConsole(options: StreamOptions): () => void {
    const {workspaceId, instanceId, tail, onOutput, onState} = options;
    const controller = new AbortController();

    let position: string | undefined = options.position?.toString();
    let failures = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;

    async function readStream(): Promise<ApiError> {
        const connection = new AbortController();
        const signal: AbortSignal = AbortSignal.any([controller.signal, connection.signal]);

        let ending: ApiError | undefined;
        let watchdog: ReturnType<typeof setTimeout> | undefined;

        function expectMore(): void {
            clearTimeout(watchdog);

            watchdog = setTimeout(() => connection.abort(), SILENCE_LIMIT);
        }

        function receive({id, type, data}: FeedMessage): void {
            if (type === "end") {
                const {code, message} = JSON.parse(data) as Schema<"SessionEnd">;

                ending = new ApiError(code, message, 0);
            } else if (type === "output") {
                onOutput(JSON.parse(data) as Schema<"ConsoleOutput">);

                position = id;
            }
        }

        expectMore();

        try {
            const body = await unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}/console/stream", {
                signal,
                parseAs: "stream",
                params: {
                    path: {workspaceId, instanceId},
                    ...(position === undefined ? {query: {tail}} : {header: {"Last-Event-ID": position}}),
                },
            }));

            onState({kind: "live"});

            const parse: (chunk: string) => void = createParser(receive);
            const reader = body.pipeThrough(new TextDecoderStream()).getReader();

            while (ending === undefined) {
                const {done, value} = await reader.read();

                if (done) {
                    break;
                }

                expectMore();
                parse(value);
            }

            // Reading stops at the reason, although the server may not have closed the connection yet.
            connection.abort();
        } catch (exception) {
            if (exception instanceof ApiError) {
                return exception;
            }
        } finally {
            clearTimeout(watchdog);
        }

        return ending ?? new ApiError("session_lost", "The connection was interrupted.", 0);
    }

    async function maintain(): Promise<void> {
        while (!controller.signal.aborted) {
            const began: number = Date.now();
            const error: ApiError = await readStream();

            if (controller.signal.aborted) {
                return;
            }

            if (!passes(error)) {
                onState({kind: "closed", error});

                return;
            }

            failures = Date.now() - began > PROVEN_AGE ? 1 : failures + 1;

            onState({kind: "waiting", error});

            const ceiling: number = Math.min(RETRY_CEILING, 1000 * 2 ** Math.min(failures - 1, 5));

            await new Promise(resolve => {
                timer = setTimeout(resolve, ceiling * (0.5 + Math.random() / 2));
            });
        }
    }

    onState({kind: "connecting"});

    void maintain();

    return () => {
        controller.abort();

        clearTimeout(timer);
    };
}
