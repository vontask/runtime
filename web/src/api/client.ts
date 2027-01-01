import createClient from "openapi-fetch";

import type {components, paths} from "./generated/schema";

export type Schema<Name extends keyof components["schemas"]> = components["schemas"][Name];

export const api = createClient<paths>({baseUrl: "/api/v1"});

/** A structured failure from the API, or a synthetic `unreachable` when no response arrived. */
export class ApiError extends Error {
    public override readonly name = "ApiError";

    public constructor(
        public readonly code: string,
        message: string,
        public readonly status: number,
        public readonly details: Readonly<Record<string, unknown>> = {},
        public readonly requestId?: string,
        options?: ErrorOptions,
    ) {
        super(message, options);
    }
}

interface Outcome<Data> {
    readonly data?: Data;
    readonly error?: unknown;
    readonly response: Response;
}

/** Explains an unsuccessful response from its body. */
export function readFailure(body: unknown, status: number): ApiError {
    if (typeof body === "object" && body !== null && "error" in body) {
        const detail = body.error as Partial<Schema<"ErrorDetail">> | null;

        if (typeof detail?.code === "string" && typeof detail.message === "string") {
            return new ApiError(detail.code, detail.message, status, detail.details ?? {}, detail.requestId);
        }
    }

    if (status === 413) {
        return new ApiError(
            "request_too_large",
            "A proxy in front of Runtime refused the request as too large. The operator can set "
                + "RUNTIME_TRANSFER_REQUEST_BYTES to the proxy's limit. Start the transfer again afterwards.",
            status,
        );
    }

    // A proxy in front of a stopped server answers with its own body.
    if (status >= 500) {
        return new ApiError("unreachable", "The Runtime server is not responding.", status);
    }

    return new ApiError("unexpected", `The server returned status ${status} without an explanation.`, status);
}

async function awaitOutcome<Data>(request: Promise<Outcome<Data>>): Promise<Outcome<Data>> {
    try {
        return await request;
    } catch (exception) {
        if (exception instanceof DOMException && exception.name === "AbortError") {
            throw exception;
        }

        throw new ApiError(
            "unreachable",
            "The Runtime server cannot be reached.",
            0,
            {},
            undefined,
            {cause: exception},
        );
    }
}

/** Returns the body of a successful response and throws `ApiError` for everything else. */
export async function unwrap<Data>(request: Promise<Outcome<Data>>): Promise<NonNullable<Data>> {
    const outcome: Outcome<Data> = await awaitOutcome(request);

    if (!outcome.response.ok || outcome.data === undefined || outcome.data === null) {
        throw readFailure(outcome.error, outcome.response.status);
    }

    return outcome.data;
}

/** Returns the body of a successful response, which may have none. */
export async function accept<Data>(request: Promise<Outcome<Data>>): Promise<Data | undefined> {
    const outcome: Outcome<Data> = await awaitOutcome(request);

    if (!outcome.response.ok) {
        throw readFailure(outcome.error, outcome.response.status);
    }

    return outcome.response.status === 204 ? undefined : outcome.data;
}

/** Accepts a successful response that has no body. */
export async function settle(request: Promise<Outcome<unknown>>): Promise<void> {
    await accept(request);
}

/** Ends the session. Returns the address that also ends it at the identity provider, if there is one. */
export async function signOut(): Promise<string | undefined> {
    const ended: Schema<"SessionEnded"> | undefined = await accept(api.DELETE("/sessions/current"));

    return ended?.signOutUrl;
}

export function isCode(error: unknown, ...codes: readonly string[]): boolean {
    return error instanceof ApiError && codes.includes(error.code);
}

interface Page<Item> {
    readonly items: readonly Item[];
    readonly nextCursor?: string;
}

const PAGE_CEILING = 50;

/** The largest page the API returns. */
export const PAGE_SIZE = 200;

/** Reads a complete bounded collection, such as the scope tree. History uses paged queries instead. */
export async function collect<Item>(load: (cursor?: string) => Promise<Page<Item>>): Promise<readonly Item[]> {
    const items: Item[] = [];

    let cursor: string | undefined;

    for (let count = 0; count < PAGE_CEILING; count++) {
        const page: Page<Item> = await load(cursor);

        items.push(...page.items);

        if (page.nextCursor === undefined || page.nextCursor === "") {
            return items;
        }

        cursor = page.nextCursor;
    }

    throw new ApiError("too_many_pages", `This list has more than ${PAGE_CEILING * PAGE_SIZE} items.`, 200);
}

/** Creates an idempotency key. `crypto.randomUUID` is missing when Runtime is served over plain HTTP on a LAN. */
export function createKey(): string {
    return Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, "0")).join("");
}
