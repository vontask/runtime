import type {MessageError} from "../../../../../sdk/dashboard/src/protocol";
import {requestEndpoint, type ActivationRequest, type FrameReply, type FrameRequest} from "../frame/frame-request";

function readError(value: unknown, status: number): MessageError {
    if (typeof value === "object" && value !== null) {
        const body = value as {readonly error?: unknown};
        const error: unknown = body.error;

        if (typeof error === "object" && error !== null) {
            const record = error as {readonly code?: unknown; readonly message?: unknown; readonly retryable?: unknown};

            if (typeof record.code === "string" && record.code !== "" && typeof record.message === "string"
                && record.message !== "") {
                return {
                    code: record.code,
                    message: record.message,
                    ...(typeof record.retryable === "boolean" ? {retryable: record.retryable} : {}),
                };
            }
        }
    }

    return {
        code: "request_failed",
        message: `The plugin request failed with status ${status}.`,
        retryable: status >= 500,
    };
}

function requestPayload(request: FrameRequest): ActivationRequest {
    if ("operationId" in request) {
        return {
            operationId: request.operationId,
            ...(request.parameters === undefined ? {} : {parameters: request.parameters}),
            ...(Object.prototype.hasOwnProperty.call(request, "body") ? {body: request.body} : {}),
        };
    }

    return {
        method: request.method,
        ...(Object.prototype.hasOwnProperty.call(request, "params") ? {params: request.params} : {}),
    };
}

/**
 * Sends one validated frame request to the activation's request endpoint. The browser carries the person's session,
 * and the server decides what the plugin may do under the intersection rule.
 */
export async function sendActivationRequest(request: FrameRequest, signal: AbortSignal): Promise<FrameReply> {
    const headers: Record<string, string> = {"Content-Type": "application/json"};

    if (request.idempotencyKey !== undefined) {
        headers["Idempotency-Key"] = request.idempotencyKey;
    }

    const response: Response = await fetch(requestEndpoint(request.workspaceId, request.activationId), {
        method: "POST",
        credentials: "same-origin",
        headers,
        body: JSON.stringify(requestPayload(request)),
        signal,
    });

    let value: unknown;

    try {
        value = await response.json();
    } catch {
        value = undefined;
    }

    if (!response.ok) {
        return {ok: false, error: readError(value, response.status)};
    }

    if (typeof value === "object" && value !== null && "result" in value) {
        return {ok: true, result: (value as {readonly result: unknown}).result};
    }

    return {ok: true, result: value};
}
