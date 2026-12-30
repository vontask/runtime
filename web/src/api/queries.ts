/* eslint-disable @typescript-eslint/explicit-module-boundary-types -- Query options infer types from the schema. */
import {infiniteQueryOptions, keepPreviousData, queryOptions} from "@tanstack/react-query";

import {api, collect, PAGE_SIZE, settle, unwrap, type Schema} from "./client";

/*
 * Every workspace key is [workspaceId, resource, ...]. The resource equals the prefix of the event types that change
 * it, which is how the event feed finds what to refresh. Immutable records use "history" and are never refreshed.
 */

const limit = PAGE_SIZE;

const HISTORY_SIZE = 50;

const paging = {
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page: {readonly nextCursor?: string}) => page.nextCursor || undefined,
};

export interface Filter {
    readonly applicationId?: string | undefined;
    readonly environmentId?: string | undefined;
}

export const setupQuery = queryOptions({
    queryKey: ["setup"],
    queryFn: ({signal}) => unwrap(api.GET("/setup", {signal})),
});

export const principalQuery = queryOptions({
    queryKey: ["principal"],
    queryFn: ({signal}) => unwrap(api.GET("/me", {signal})),
    staleTime: 60_000,
});

export const versionQuery = queryOptions({
    queryKey: ["version"],
    queryFn: ({signal}) => unwrap(api.GET("/version", {signal})),
    staleTime: Infinity,
});

export function workspaceQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "workspace"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}", {signal, params: {path: {workspaceId}}})),
    });
}

export function scopesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "scope"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/scopes", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
        staleTime: 30_000,
    });
}

export function environmentsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "environment"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/environments", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor, archived: true}},
        }))),
        staleTime: 30_000,
    });
}

export function targetsQuery(workspaceId: string, filter: Filter = {}) {
    return queryOptions({
        queryKey: [workspaceId, "target", filter],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/targets", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor, ...filter}},
        }))),
    });
}

export function instancesQuery(workspaceId: string, filter: Filter & {readonly agentId?: string} = {}) {
    return queryOptions({
        queryKey: [workspaceId, "instance", filter],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/instances", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor, ...filter}},
        }))),
    });
}

export function agentsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "agent"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/agents", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
    });
}

export function enrolmentsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "enrolment"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/enrolments", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
    });
}

export function capacityQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "capacity"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/capacity", {
            signal,
            params: {path: {workspaceId}},
        })),
    });
}

export function secretsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "secret"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/secrets", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
    });
}

export function versionsQuery(workspaceId: string, secretId: string) {
    return queryOptions({
        queryKey: [workspaceId, "secret", secretId, "versions"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/secrets/{secretId}/versions",
            {signal, params: {path: {workspaceId, secretId}, query: {limit, cursor}}},
        ))),
    });
}

export function membersQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "member"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/members", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
    });
}

export function grantsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "grant"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/grants", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
    });
}

export function tokensQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "token"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/tokens", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
    });
}

export function entriesQuery(workspaceId: string, scopeId: string) {
    return queryOptions({
        queryKey: [workspaceId, "revision", "entries", scopeId],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/scopes/{scopeId}/entries",
            {signal, params: {path: {workspaceId, scopeId}, query: {limit, cursor}}},
        ))),
    });
}

export function entryQuery(workspaceId: string, entryId: string) {
    return queryOptions({
        queryKey: [workspaceId, "revision", "entry", entryId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/entries/{entryId}", {
            signal,
            params: {path: {workspaceId, entryId}},
        })),
    });
}

export interface EffectiveRequest {
    readonly scopeId: string;
    readonly environmentId: string;
    readonly draftId?: string | undefined;
    readonly revision?: number | undefined;
}

export function effectiveQuery(workspaceId: string, request: EffectiveRequest) {
    const {scopeId, ...query} = request;

    return queryOptions({
        queryKey: [workspaceId, request.draftId === undefined ? "revision" : "draft", "effective", request],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/applications/{scopeId}/effective", {
            signal,
            params: {path: {workspaceId, scopeId}, query},
        })),
        retry: false,
    });
}

export function draftsQuery(workspaceId: string, state?: Schema<"DraftState">) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "draft", "list", state],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/drafts", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, state}},
        })),
        ...paging,
    });
}

export function draftQuery(workspaceId: string, draftId: string) {
    return queryOptions({
        queryKey: [workspaceId, "draft", "one", draftId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/drafts/{draftId}", {
            signal,
            params: {path: {workspaceId, draftId}},
        })),
    });
}

export function changesQuery(workspaceId: string, draftId: string) {
    return queryOptions({
        queryKey: [workspaceId, "draft", "changes", draftId],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/drafts/{draftId}/changes",
            {signal, params: {path: {workspaceId, draftId}, query: {limit, cursor}}},
        ))),
    });
}

export function previewQuery(workspaceId: string, draftId: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "draft", "preview", draftId],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/drafts/{draftId}/preview", {
            signal,
            params: {path: {workspaceId, draftId}, query: {limit, cursor: pageParam}},
        })),
        ...paging,
    });
}

export interface DiffRequest {
    readonly applicationId: string;
    readonly environmentId: string;
}

export function diffQuery(workspaceId: string, draftId: string, request: DiffRequest) {
    return queryOptions({
        queryKey: [workspaceId, "draft", "diff", draftId, request],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/drafts/{draftId}/diff", {
            signal,
            params: {path: {workspaceId, draftId}, query: request},
        })),
        retry: false,
    });
}

export function revisionsQuery(workspaceId: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "revision", "list"],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/revisions", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam}},
        })),
        ...paging,
    });
}

export function revisionQuery(workspaceId: string, number: number) {
    return queryOptions({
        queryKey: [workspaceId, "history", "revision", number],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/revisions/{number}", {
            signal,
            params: {path: {workspaceId, number}},
        })),
        staleTime: Infinity,
    });
}

export function writtenQuery(workspaceId: string, number: number) {
    return queryOptions({
        queryKey: [workspaceId, "history", "written", number],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/revisions/{number}/entries",
            {signal, params: {path: {workspaceId, number}, query: {limit, cursor}}},
        ))),
        staleTime: Infinity,
    });
}

export function releasesQuery(workspaceId: string, filter: Filter = {}) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "release", "list", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/releases", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
    });
}

export function releaseQuery(workspaceId: string, releaseId: string) {
    return queryOptions({
        queryKey: [workspaceId, "history", "release", releaseId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/releases/{releaseId}", {
            signal,
            params: {path: {workspaceId, releaseId}},
        })),
        staleTime: Infinity,
    });
}

export function manifestQuery(workspaceId: string, releaseId: string) {
    return queryOptions({
        queryKey: [workspaceId, "history", "manifest", releaseId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/releases/{releaseId}/manifest", {
            signal,
            params: {path: {workspaceId, releaseId}},
        })),
        staleTime: Infinity,
    });
}

export interface DeploymentFilter extends Filter {
    readonly state?: Schema<"DeploymentState"> | undefined;
}

export function deploymentsQuery(workspaceId: string, filter: DeploymentFilter = {}) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "deployment", "list", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/deployments", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

export function deploymentQuery(workspaceId: string, deploymentId: string) {
    return queryOptions({
        queryKey: [workspaceId, "deployment", "one", deploymentId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/deployments/{deploymentId}", {
            signal,
            params: {path: {workspaceId, deploymentId}},
        })),
    });
}

export interface OperationFilter extends Filter {
    readonly instanceId?: string;
    readonly deploymentId?: string;
    readonly agentId?: string;
    readonly state?: Schema<"OperationState">;
}

export function operationsQuery(workspaceId: string, filter: OperationFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "operation", "list", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/operations", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
    });
}

export function operationQuery(workspaceId: string, operationId: string) {
    return queryOptions({
        queryKey: [workspaceId, "operation", "one", operationId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/operations/{operationId}", {
            signal,
            params: {path: {workspaceId, operationId}},
        })),
    });
}

export interface AuditFilter {
    readonly principalId?: string | undefined;
    readonly resourceId?: string | undefined;
    readonly action?: string | undefined;
}

export function auditsQuery(workspaceId: string, filter: AuditFilter = {}) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "audit", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/audit", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

/** Where the bytes of a file come from. */
export type ContentSource =
    | {readonly kind: "entry"; readonly entryId: string; readonly revision?: number | undefined}
    | {readonly kind: "change"; readonly draftId: string; readonly changeId: string}
    | {readonly kind: "release"; readonly releaseId: string; readonly path: string}
    | ({readonly kind: "effective"; readonly path: string} & EffectiveRequest);

export interface FileBytes {
    readonly bytes: Uint8Array;
    /** Undefined when the bytes are not valid UTF-8 text. */
    readonly text: string | undefined;
}

function fetchBytes(workspaceId: string, source: ContentSource, signal?: AbortSignal) {
    const options = {signal: signal ?? null, parseAs: "arrayBuffer"} as const;

    switch (source.kind) {
        case "entry":
            return api.GET("/workspaces/{workspaceId}/entries/{entryId}/content", {
                ...options,
                params: {path: {workspaceId, entryId: source.entryId}, query: {revision: source.revision}},
            });
        case "change":
            return api.GET("/workspaces/{workspaceId}/drafts/{draftId}/changes/{changeId}/content", {
                ...options,
                params: {path: {workspaceId, draftId: source.draftId, changeId: source.changeId}},
            });
        case "release":
            return api.GET("/workspaces/{workspaceId}/releases/{releaseId}/content", {
                ...options,
                params: {path: {workspaceId, releaseId: source.releaseId}, query: {path: source.path}},
            });
        case "effective":
            return api.GET("/workspaces/{workspaceId}/applications/{scopeId}/effective/content", {
                ...options,
                params: {
                    path: {workspaceId, scopeId: source.scopeId},
                    query: {
                        path: source.path,
                        environmentId: source.environmentId,
                        draftId: source.draftId,
                        revision: source.revision,
                    },
                },
            });
    }
}

export function decodeText(bytes: Uint8Array): string | undefined {
    if (bytes.includes(0)) {
        return undefined;
    }

    try {
        return new TextDecoder("utf-8", {fatal: true}).decode(bytes);
    } catch {
        return undefined;
    }
}

export async function loadBytes(workspaceId: string, source: ContentSource, signal?: AbortSignal): Promise<FileBytes> {
    const outcome = await fetchBytes(workspaceId, source, signal);

    await settle(Promise.resolve(outcome));

    const bytes = new Uint8Array((outcome.data) ?? new ArrayBuffer(0));

    return {bytes, text: decodeText(bytes)};
}

export function contentQuery(workspaceId: string, source: ContentSource) {
    const drafted: boolean = source.kind === "change" || (source.kind === "effective" && source.draftId !== undefined);

    return queryOptions({
        queryKey: [workspaceId, drafted ? "draft" : "revision", "content", source],
        queryFn: ({signal}) => loadBytes(workspaceId, source, signal),
        retry: false,
    });
}
