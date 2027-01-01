import type {MessageError} from "../../../../../sdk/dashboard/src/protocol";

/** The request body the activation endpoint accepts, besides the route identifiers and Idempotency-Key header. */
export type ActivationRequest =
    | {
        readonly operationId: string;
        readonly parameters?: Readonly<Record<string, unknown>>;
        readonly body?: unknown;
    }
    | {
        readonly method: string;
        readonly params?: unknown;
    };

/**
 * One validated frame request, shaped for
 * `POST /api/v1/workspaces/{workspaceId}/extensions/activations/{activationId}/requests`.
 */
export type FrameRequest = {
    readonly workspaceId: string;
    readonly activationId: string;
    readonly idempotencyKey?: string;
} & ActivationRequest;

/** The endpoint's answer, before it is carried back to the frame. */
export type FrameReply =
    | {readonly ok: true; readonly result: unknown}
    | {readonly ok: false; readonly error: MessageError};

/** Performs the activation request. Passed to the frame component as its `request` property. */
export type FrameRequestHandler = (request: FrameRequest, signal: AbortSignal) => Promise<FrameReply>;

/** The public API path of the activation request endpoint. */
export function requestEndpoint(workspaceId: string, activationId: string): string {
    return `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/extensions/activations/`
        + `${encodeURIComponent(activationId)}/requests`;
}
