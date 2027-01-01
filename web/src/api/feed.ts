import type {QueryClient} from "@tanstack/react-query";

import {refreshResources} from "./refresh";

export type FeedState = "connecting" | "live" | "lost";

export interface FeedMessage {
    readonly id: string | undefined;
    readonly type: string;
    readonly data: string;
}

/** Splits a server-sent event stream into messages. A chunk may end anywhere, including inside a line ending. */
export function createParser(emit: (message: FeedMessage) => void): (chunk: string) => void {
    let buffer = "";
    let id: string | undefined;
    let type = "";
    let data: string[] = [];

    function readLine(line: string): void {
        if (line === "") {
            if (data.length > 0) {
                emit({id, type: type === "" ? "message" : type, data: data.join("\n")});
            }

            type = "";
            data = [];

            return;
        }

        const colon: number = line.indexOf(":");

        if (colon === 0) {
            return;
        }

        const field: string = colon === -1 ? line : line.slice(0, colon);
        const value: string = colon === -1 ? "" : line.slice(colon + 1).replace(/^ /, "");

        if (field === "id") {
            id = value;
        } else if (field === "event") {
            type = value;
        } else if (field === "data") {
            data.push(value);
        }
    }

    return chunk => {
        buffer += chunk;

        // A trailing carriage return waits for the next chunk, which may complete a CRLF pair.
        const lines: string[] = buffer.split(/\r\n|\n|\r(?!$)/);

        buffer = lines.pop() ?? "";

        lines.forEach(readLine);
    };
}

/** Resources whose cached data also depends on a changed resource. */
const DEPENDANTS: Readonly<Record<string, readonly string[]>> = {
    attention: ["loop"],
    audit: ["retention"],
    backup: [],
    bulk_operation: [],
    discovered_file: ["discovery"],
    governance: ["proposal", "deployment"],
    inventory: ["discovery"],
    loop: ["proposal"],
    policy: ["proposal", "deployment", "draft", "loop", "discovery"],
    proposal: ["draft", "loop"],
    retention: [],
    agent: ["capacity", "instance", "target", "enrolment", "monitoring"],
    deployment: ["target", "instance", "loop", "discovery"],
    draft: ["discovery"],
    enrolment: ["agent"],
    environment: ["proposal", "monitoring"],
    grant: ["scope", "proposal", "deployment", "group", "instance_access", "monitoring"],
    group: ["scope", "grant", "instance_access", "proposal", "monitoring"],
    hold: ["instance"],
    instance: ["target", "capacity", "retained", "monitoring"],
    instance_access: ["group", "grant", "monitoring"],
    instance_grant: ["monitoring"],
    member: ["grant", "instance_grant", "instance_access", "proposal", "deployment"],
    mirror: [],
    mirror_recovery: ["mirror"],
    monitoring: [],
    operation: ["instance", "deployment", "retained"],
    release: [],
    revision: ["workspace", "draft", "proposal", "template", "loop", "discovery", "mirror"],
    scope: [
        "policy", "proposal", "deployment", "group", "grant", "instance_access",
        "target", "draft", "secret", "template", "asset", "monitoring",
    ],
    secret: [],
    target: ["instance", "capacity", "monitoring"],
    template: [],
    token: ["grant", "instance_grant", "instance_access", "proposal", "deployment"],
    transfer: [],
    workspace: [],
};

/** A busy fleet reports its instances all the time, but only these events change which groups hold one. */
const MEMBERSHIP: ReadonlySet<string> = new Set(["instance.created", "instance.removed", "instance.labelled"]);

/** Returns undefined for an unknown event, whose effect can only be covered by refreshing everything. */
export function resolveResources(type: string): readonly string[] | undefined {
    const prefix: string = type.split(".", 1)[0] ?? "";
    const dependants: readonly string[] | undefined = DEPENDANTS[prefix];

    if (dependants === undefined) {
        return undefined;
    }

    return [prefix, ...dependants, ...(MEMBERSHIP.has(type) ? ["group", "grant", "instance_access"] : [])];
}

const FLUSH_DELAY = 250;
const RETRY_CEILING = 30_000;

interface FeedOptions {
    readonly workspaceId: string;
    readonly client: QueryClient;
    readonly onState: (state: FeedState) => void;
    readonly onDenied: () => void;
}

/**
 * Follows a workspace's event stream and refreshes cached queries. It reads the stream with `fetch` because
 * `EventSource` forgets its position when it has to be recreated after a rejected connection.
 */
export function followEvents({workspaceId, client, onState, onDenied}: FeedOptions): () => void {
    const controller = new AbortController();
    const pending = new Set<string>();

    let position: string | undefined;
    let failures = 0;
    let missed = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    function refreshAll(): void {
        pending.clear();

        void refreshResources(client, workspaceId, resource => resource !== "history");
    }

    function flushPending(): void {
        timer = undefined;

        const changed: ReadonlySet<string> = new Set([...pending, "audit"]);

        pending.clear();

        void refreshResources(client, workspaceId, resource => changed.has(resource));
    }

    function receive({id, type}: FeedMessage): void {
        // `stream.ready` after an interruption means the server did not resume, so changes may have been missed.
        const reload: boolean = type === "stream.reset" || (type === "stream.ready" && missed);

        missed = false;

        if (id !== undefined && id !== "") {
            position = id;
        }

        if (reload) {
            refreshAll();
        }

        if (type.startsWith("stream.")) {
            return;
        }

        const resources: readonly string[] | undefined = resolveResources(type);

        if (resources === undefined) {
            refreshAll();

            return;
        }

        resources.forEach(resource => pending.add(resource));

        timer ??= setTimeout(flushPending, FLUSH_DELAY);
    }

    async function readStream(): Promise<void> {
        const headers = new Headers({Accept: "text/event-stream"});

        if (position !== undefined) {
            headers.set("Last-Event-ID", position);
        }

        const response: Response = await fetch(`/api/v1/workspaces/${workspaceId}/events`, {
            headers,
            signal: controller.signal,
        });

        if (response.status === 401) {
            onDenied();
        }

        if (!response.ok || response.body === null) {
            throw new Error(`Event stream returned ${response.status}`);
        }

        // Without a position the server cannot replay, so an interruption before the first event still needs a reload.
        if (missed && position === undefined) {
            refreshAll();
        }

        failures = 0;

        onState("live");

        const parse: (chunk: string) => void = createParser(receive);
        const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();

        for (;;) {
            const {done, value} = await reader.read();

            if (done) {
                return;
            }

            parse(value);
        }
    }

    async function maintain(): Promise<void> {
        while (!controller.signal.aborted) {
            let broken = false;

            try {
                await readStream();
            } catch {
                broken = true;
            }

            if (controller.signal.aborted) {
                return;
            }

            missed = true;

            // A clean close is routine behind a proxy, so it reconnects before telling anyone.
            if (broken) {
                failures += 1;

                onState("lost");
            }

            const ceiling: number = Math.min(RETRY_CEILING, 1000 * 2 ** Math.min(failures, 5));

            await new Promise(resolve => setTimeout(resolve, ceiling * (0.5 + Math.random() / 2)));
        }
    }

    void maintain();

    return () => {
        controller.abort();

        clearTimeout(timer);
    };
}
