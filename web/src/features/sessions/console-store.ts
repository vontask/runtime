import {ApiError, api, unwrap, type Schema} from "@/api/client";

import {ConsoleBuffer, findPosition, type BufferView} from "./console-buffer";
import {followConsole, type StreamState} from "./console-stream";

export interface ConsoleView extends BufferView {
    readonly state: StreamState;
    /** Whether the newest output stays in sight. */
    readonly following: boolean;
    readonly loading: boolean;
    /** Why earlier output could not be loaded. */
    readonly error: Error | undefined;
    /** The position that the reader asked to see, such as that of a search result. */
    readonly focus: number | undefined;
    /** Grows whenever the rows are replaced instead of extended. */
    readonly edition: number;
}

export interface ConsoleStore {
    readonly read: () => ConsoleView;
    readonly watch: (listener: () => void) => () => void;
    readonly start: () => () => void;
    readonly reconnect: () => void;
    readonly follow: (following: boolean) => void;
    readonly visit: (position: number) => void;
    readonly recall: () => Promise<void>;
    readonly echo: (command: string) => void;
}

const TAIL = 500;

/** The most lines that one request may return. */
export const HISTORY_LIMIT = 1000;

/** Output can arrive far faster than anybody reads, so the page is drawn at most this often, in milliseconds. */
const DRAW_PERIOD = 80;

/** Joins the stream, the history, and the buffer of one instance's console. */
export function createConsole(workspaceId: string, instanceId: string): ConsoleStore {
    const buffer = new ConsoleBuffer();
    const listeners = new Set<() => void>();

    let state: StreamState = {kind: "connecting"};
    let following = true;
    let loading = false;
    let error: Error | undefined;
    let focus: number | undefined;
    let edition = 0;
    let stale = false;
    let stop: (() => void) | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let view: ConsoleView = describe();

    function describe(): ConsoleView {
        return {...buffer.view(), state, following, loading, error, focus, edition};
    }

    function publish(): void {
        clearTimeout(timer);

        timer = undefined;
        view = describe();

        listeners.forEach(listener => listener());
    }

    function receive(output: Schema<"ConsoleOutput">): void {
        const first: boolean = stale;

        // The rows on display stay until there is something to replace them.
        if (first) {
            buffer.clear();

            edition++;
            stale = false;
        }

        buffer.append(output, !following);

        // Somebody who came for one line needs to see what led to it.
        if (first && focus !== undefined) {
            void recall();
        }

        timer ??= setTimeout(publish, DRAW_PERIOD);
    }

    function connect(position?: number): void {
        stop?.();

        stale = true;
        error = undefined;
        loading = false;
        focus = position;

        stop = followConsole({
            workspaceId,
            instanceId,
            position,
            tail: TAIL,
            onOutput: receive,
            onState: next => {
                state = next;

                publish();
            },
        });
    }

    async function recall(): Promise<void> {
        const before: number | undefined = findPosition(buffer.view().rows);
        const current: number = edition;

        if (loading || stale || before === undefined) {
            return;
        }

        loading = true;
        error = undefined;

        publish();

        try {
            const output = await unwrap(api.GET(
                "/workspaces/{workspaceId}/instances/{instanceId}/console/history",
                {params: {path: {workspaceId, instanceId}, query: {before, limit: HISTORY_LIMIT}}},
            ));

            if (current === edition && !stale) {
                buffer.prepend(output);
            }
        } catch (exception) {
            error = exception instanceof ApiError ? exception : new Error("The request failed.", {cause: exception});
        }

        loading = false;

        publish();
    }

    return {
        read: () => view,
        watch: listener => {
            listeners.add(listener);

            return () => listeners.delete(listener);
        },
        start: () => {
            connect(focus);

            return () => {
                stop?.();
                clearTimeout(timer);

                timer = undefined;
            };
        },
        reconnect: () => {
            following = true;

            connect();
        },
        follow: next => {
            if (next === following) {
                return;
            }

            following = next;

            if (next && buffer.view().behind) {
                connect();
            } else if (next) {
                buffer.catchUp();
            }

            publish();
        },
        visit: position => {
            following = false;

            connect(position);
        },
        recall,
        echo: command => {
            buffer.echo(command);

            publish();
        },
    };
}
