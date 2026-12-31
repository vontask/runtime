import {ApiError, api, unwrap, type Schema} from "@/api/client";
import {createParser, type FeedMessage} from "@/api/feed";

import type {StreamState} from "./console-stream";

interface UsageStreamOptions {
    readonly workspaceId: string;
    readonly instanceId: string;
    readonly onUsage: (usage: Schema<"Usage">) => void;
    readonly onState: (state: StreamState) => void;
}

const RETRY_CEILING = 30_000;

const SILENCE_LIMIT = 45_000;

const PROVEN_AGE = 10_000;

const TRANSIENT: ReadonlySet<string> = new Set([
    "rate_limited",
    "server_stopping",
    "session_ended",
    "session_lost",
    "unreachable",
]);

function passes({code, status}: ApiError): boolean {
    return TRANSIENT.has(code) || status >= 500;
}

/**
 * Follows one instance's latest measurement. The stream resumes from the last measurement time, and a reset sends a
 * complete current value. Unknown and stale values are delivered as they are, never converted to zero.
 */
export function followUsage(options: UsageStreamOptions): () => void {
    const {workspaceId, instanceId, onUsage, onState} = options;
    const controller = new AbortController();

    let position: string | undefined;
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
            } else if (type === "usage") {
                onUsage(JSON.parse(data) as Schema<"Usage">);

                if (id !== undefined && id !== "") {
                    position = id;
                }
            } else if (type === "usage.reset") {
                position = undefined;
            }
        }

        expectMore();

        try {
            const body = await unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}/usage/stream", {
                signal,
                parseAs: "stream",
                params: {
                    path: {workspaceId, instanceId},
                    ...(position === undefined ? {} : {header: {"Last-Event-ID": position}}),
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

            connection.abort();
        } catch (exception) {
            if (exception instanceof ApiError) {
                return exception;
            }
        } finally {
            clearTimeout(watchdog);
        }

        return ending ?? new ApiError("session_lost", "The usage stream was interrupted.", 0);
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
