// @vitest-environment node
import {afterEach, beforeEach, describe, expect, it, vi} from "vitest";

import type {Schema} from "@/api/client";
import {countCells, markMatches, parseAnsi, stripAnsi} from "@/features/sessions/ansi-text";
import {rememberCommand} from "@/features/sessions/command-field";
import {ConsoleBuffer} from "@/features/sessions/console-buffer";
import {createConsole, type ConsoleStore} from "@/features/sessions/console-store";
import {followConsole, type StreamState} from "@/features/sessions/console-stream";

type Output = Schema<"ConsoleOutput">;

// The client captures both when it is imported. Node's Request also refuses relative addresses.
const network = vi.hoisted(() => {
    const Native = globalThis.Request;
    const hooks = {answer: ({url}: Request): Promise<Response> => Promise.reject(new Error(`No server for ${url}.`))};

    globalThis.fetch = input => hooks.answer(input as Request);

    globalThis.Request = class extends Native {
        public constructor(input: RequestInfo | URL, options?: RequestInit) {
            super(typeof input === "string" ? new URL(input, "http://runtime.test") : input, options);
        }
    };

    return hooks;
});

function lines(start: number, count: number, extra: Partial<Output> = {}): Output {
    return {
        lines: Array.from({length: count}, (_, index) => ({
            position: start + index,
            at: "2026-12-01T02:00:00Z",
            stream: "stdout",
            text: `line ${start + index}`,
            dropped: 0,
        })),
        next: start + count,
        lost: false,
        earlier: false,
        ...extra,
    };
}

describe("parseAnsi", () => {
    it("reads named, indexed, and true colours as colours of the theme", () => {
        expect(parseAnsi("\u001b[1;31mERROR\u001b[0m stop")).toEqual([
            {colour: "red", bold: true, text: "ERROR"},
            {text: " stop"},
        ]);

        expect(parseAnsi("\u001b[38;5;46mx")[0]?.colour).toBe("green");
        expect(parseAnsi("\u001b[38;2;10;20;250mx")[0]?.colour).toBe("blue");
        expect(parseAnsi("\u001b[38:2::250:20:10mx")[0]?.colour).toBe("red");
        expect(parseAnsi("\u001b[42mx")[0]?.wash).toBe("green");
    });

    it("drops every other control sequence, even an unfinished one", () => {
        expect(stripAnsi("a\u001b[2Jb\u001b]0;title\u0007c\u001b[3")).toBe("abc");
        expect(stripAnsi("a\u001b]8;;javascript:alert(1)\u001b\\b")).toBe("ab");
        expect(stripAnsi("\u0007\u0000ok\u009b31m")).toBe("ok");
        expect(stripAnsi("\u001b]0;never closed")).toBe("");
    });

    it("keeps markup as plain text", () => {
        expect(parseAnsi("<img src=x onerror=alert(1)>")).toEqual([{text: "<img src=x onerror=alert(1)>"}]);
    });

    it("shows the last version of a line that redraws itself", () => {
        expect(stripAnsi("10%\r55%\r100%\r")).toBe("100%");
    });

    it("reads a long line of nothing but escapes in reasonable time", () => {
        const began = performance.now();

        parseAnsi("\u001b[".repeat(4096));
        parseAnsi("\u001b[31m".repeat(1600));
        parseAnsi(`\u001b]${"\u001b".repeat(8000)}`);

        expect(performance.now() - began).toBeLessThan(500);
    });

    it("counts columns without what is not visible", () => {
        expect(countCells("\u001b[31mred\u001b[0m")).toBe(3);
        expect(countCells("日本")).toBe(4);
    });

    it("marks a match that spans two colours", () => {
        const pieces = markMatches(parseAnsi("a \u001b[31mPri\u001b[0mce b"), "price");

        expect(pieces.filter(piece => piece.matched).map(piece => piece.text)).toEqual(["Pri", "ce"]);
        expect(pieces.map(piece => piece.text).join("")).toBe("a Price b");
    });
});

describe("ConsoleBuffer", () => {
    const limits = {rows: 10, characters: 1000};

    function texts(buffer: ConsoleBuffer): (string | undefined)[] {
        return buffer.view().rows.map(row => "text" in row ? row.text : row.kind);
    }

    it("lets the oldest rows make room while the reader follows", () => {
        const buffer = new ConsoleBuffer(limits);

        buffer.append(lines(1, 8), false);
        buffer.append(lines(9, 8), false);

        const {rows, earlier, behind} = buffer.view();

        expect(rows.length).toBeLessThanOrEqual(10);
        expect(texts(buffer).at(-1)).toBe("line 16");
        expect([earlier, behind]).toEqual([true, false]);
    });

    it("keeps what a reader looks at, and counts what it cannot hold", () => {
        const buffer = new ConsoleBuffer(limits);

        buffer.append(lines(1, 8), false);
        buffer.append(lines(9, 8), true);
        buffer.append(lines(17, 5), true);

        const {behind, unseen} = buffer.view();

        expect(texts(buffer)[0]).toBe("line 1");
        expect(texts(buffer)).toHaveLength(10);
        expect([behind, unseen]).toEqual([true, 13]);
    });

    it("bounds long lines by their length", () => {
        const buffer = new ConsoleBuffer(limits);
        const long = lines(1, 5);

        buffer.append({...long, lines: long.lines.map(line => ({...line, text: "x".repeat(400)}))}, false);

        expect(buffer.view().rows.length).toBeLessThanOrEqual(2);
    });

    it("shows missing output in front of the older lines that follow it", () => {
        const buffer = new ConsoleBuffer({rows: 10, characters: 1000});

        buffer.append(lines(5, 1), false);
        buffer.prepend(lines(3, 2, {lost: true, earlier: true}));

        expect(buffer.view().rows.map(({kind}) => kind)).toEqual(["lost", "line", "line", "line"]);
    });

    it("shows missing output where it belongs", () => {
        const buffer = new ConsoleBuffer(limits);
        const [first, second, third] = lines(1, 3).lines;

        buffer.append({...lines(1, 0), lines: [first!, {...second!, text: "", dropped: 40}, third!]}, false);
        buffer.append(lines(90, 1, {lost: true}), false);

        expect(texts(buffer)).toEqual(["line 1", "dropped", "line 3", "lost", "line 90"]);
    });
});

/** Serves the console's stream, and records what each connection asked for. */
class ConsoleServer {
    public readonly requests: Request[] = [];

    public refusal: (() => Response) | undefined;

    private streams: ReadableStreamDefaultController<Uint8Array>[] = [];

    public history: (address: URL) => Output = () => lines(0, 0);

    public answer(request: Request): Promise<Response> {
        const address = new URL(request.url);

        if (address.pathname.endsWith("/history")) {
            return Promise.resolve(Response.json(this.history(address)));
        }

        this.requests.push(request);

        return Promise.resolve(this.refusal?.() ?? new Response(new ReadableStream<Uint8Array>({
            start: controller => {
                this.streams.push(controller);

                // A real connection ends its body when the request is aborted.
                request.signal.addEventListener("abort", () => controller.error(request.signal.reason));
            },
        }), {headers: {"Content-Type": "text/event-stream"}}));
    }

    public send(text: string): Promise<unknown> {
        this.streams.at(-1)!.enqueue(new TextEncoder().encode(text));

        return vi.advanceTimersByTimeAsync(100);
    }

    public output(output: Output): Promise<unknown> {
        return this.send(`id: ${output.next}\nevent: output\ndata: ${JSON.stringify(output)}\n\n`);
    }

    public drop(): void {
        this.streams.at(-1)!.error(new TypeError("network error"));
    }
}

function refuse(status: number, code: string): Response {
    return Response.json({error: {code, message: code, requestId: "r"}}, {status});
}

let server: ConsoleServer;
let stop: () => void;

beforeEach(() => {
    vi.useFakeTimers();

    server = new ConsoleServer();
    network.answer = request => server.answer(request);
    stop = () => undefined;
});

afterEach(() => {
    stop();
    vi.useRealTimers();
});

describe("followConsole", () => {
    let states: StreamState[];
    let received: Output[];

    function follow(): void {
        states = [];
        received = [];

        stop = followConsole({
            workspaceId: "w",
            instanceId: "i",
            tail: 500,
            onOutput: output => received.push(output),
            onState: state => states.push(state),
        });
    }

    it("continues at the position after the last line it received", async () => {
        follow();

        await vi.advanceTimersByTimeAsync(0);
        await server.output(lines(1, 3));

        server.drop();

        await vi.advanceTimersByTimeAsync(1500);

        expect(states.map(state => state.kind)).toEqual(["connecting", "live", "waiting", "live"]);
        expect(new URL(server.requests[0]!.url).searchParams.get("tail")).toBe("500");
        expect(server.requests.map(request => request.headers.get("Last-Event-ID"))).toEqual([null, "4"]);
    });

    it("waits longer after each failure, and never gives up on an agent that is away", async () => {
        server.refusal = () => refuse(503, "agent_unreachable");

        follow();

        await vi.advanceTimersByTimeAsync(3000);

        const early = server.requests.length;

        await vi.advanceTimersByTimeAsync(120_000);

        expect(early).toBeGreaterThanOrEqual(2);
        expect(server.requests.length - early).toBeLessThan(12);
        expect(states.at(-1)).toMatchObject({kind: "waiting", error: {code: "agent_unreachable"}});
    });

    it.each(["forbidden", "session_limit", "not_found"])("stops after %s until the reader asks", async code => {
        server.refusal = () => refuse(code === "session_limit" ? 429 : 403, code);

        follow();

        await vi.advanceTimersByTimeAsync(120_000);

        expect(server.requests).toHaveLength(1);
        expect(states.at(-1)).toMatchObject({kind: "closed", error: {code}});
    });

    it("obeys the reason that the server gives for an end", async () => {
        follow();

        await vi.advanceTimersByTimeAsync(0);
        await server.send("event: end\ndata: {\"code\":\"forbidden\",\"message\":\"Access ended.\"}\n\n");

        expect(states.at(-1)).toMatchObject({kind: "closed", error: {code: "forbidden"}});
    });

    it("reconnects when the connection has gone silent, but not while the server sends comments", async () => {
        follow();

        await vi.advanceTimersByTimeAsync(30_000);
        await server.send(": still here\n\n");
        await vi.advanceTimersByTimeAsync(40_000);

        expect(server.requests).toHaveLength(1);

        await vi.advanceTimersByTimeAsync(10_000);

        expect(server.requests).toHaveLength(2);
    });
});

describe("createConsole", () => {
    let store: ConsoleStore;

    function texts(): (string | undefined)[] {
        return store.read().rows.map(row => "text" in row ? row.text : row.kind);
    }

    beforeEach(async () => {
        store = createConsole("w", "i");
        stop = store.start();

        await vi.advanceTimersByTimeAsync(0);
        await server.output(lines(10, 3, {earlier: true}));
    });

    it("loads earlier output in front of what is there", async () => {
        server.history = address => {
            expect(address.searchParams.get("before")).toBe("10");

            return lines(8, 2);
        };

        await store.recall();

        expect(texts()).toEqual(["line 8", "line 9", "line 10", "line 11", "line 12"]);
        expect(store.read().earlier).toBe(false);
    });

    it("counts new lines while the reader looks at older ones", async () => {
        store.follow(false);

        await server.output(lines(13, 4));

        expect(store.read().unseen).toBe(4);

        store.follow(true);

        expect(store.read().unseen).toBe(0);
        expect(texts().at(-1)).toBe("line 16");
    });

    it("shows the surroundings of a line from the search", async () => {
        server.history = () => lines(3, 2);

        store.visit(5);

        await vi.advanceTimersByTimeAsync(0);
        await server.output(lines(5, 2));

        expect(server.requests.at(-1)!.headers.get("Last-Event-ID")).toBe("5");
        expect(texts()).toEqual(["line 3", "line 4", "line 5", "line 6"]);
        expect(store.read()).toMatchObject({following: false, focus: 5});
    });

    it("draws a flood in few steps", async () => {
        const draw = vi.fn();

        store.watch(draw);

        for (let index = 0; index < 50; index++) {
            void server.output(lines(20 + index * 100, 100));
        }

        await vi.advanceTimersByTimeAsync(200);

        expect(draw.mock.calls.length).toBeLessThan(5);
        expect(store.read().rows.length).toBeLessThanOrEqual(10_000);
    });
});

it("recalls a repeated command once, and only so many", () => {
    expect(rememberCommand(["list"], "list")).toEqual(["list"]);
    expect(rememberCommand(["list"], "stop")).toEqual(["list", "stop"]);
    expect(rememberCommand(Array.from({length: 100}, (_, index) => `${index}`), "new")).toHaveLength(100);
});
