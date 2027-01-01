/* eslint-disable @typescript-eslint/explicit-module-boundary-types -- Query options infer types from the schema. */
import {queryOptions, useQueryClient} from "@tanstack/react-query";

import {api, collect, PAGE_SIZE, unwrap} from "@/api/client";

export function workspaceExtensionsKey(workspaceId: string) {
    return ["workspace-extensions", workspaceId] as const;
}

export function availablePluginsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [...workspaceExtensionsKey(workspaceId), "available"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/extensions/available", {
            signal,
            params: {path: {workspaceId}},
        })),
        retry: false,
    });
}

export function activationsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [...workspaceExtensionsKey(workspaceId), "activations"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/extensions/activations", {
            signal,
            params: {path: {workspaceId}, query: {limit: PAGE_SIZE, cursor}},
        }))),
        retry: false,
    });
}

export function activationQuery(workspaceId: string, activationId: string) {
    return queryOptions({
        queryKey: [...workspaceExtensionsKey(workspaceId), "activation", activationId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/extensions/activations/{activationId}", {
            signal,
            params: {path: {workspaceId, activationId}},
        })),
        retry: false,
    });
}

export function approvalsQuery(workspaceId: string, activationId: string) {
    return queryOptions({
        queryKey: [...workspaceExtensionsKey(workspaceId), "approvals", activationId],
        queryFn: ({signal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}/approvals",
            {signal, params: {path: {workspaceId, activationId}}},
        )),
        retry: false,
    });
}

export function activationSettingsQuery(workspaceId: string, activationId: string) {
    return queryOptions({
        queryKey: [...workspaceExtensionsKey(workspaceId), "settings", activationId],
        queryFn: ({signal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}/settings",
            {signal, params: {path: {workspaceId, activationId}}},
        )),
        retry: false,
    });
}

export const RECENT_LOG_LIMIT = 50;

export function activationLogsQuery(workspaceId: string, activationId: string) {
    return queryOptions({
        queryKey: [...workspaceExtensionsKey(workspaceId), "logs", activationId],
        queryFn: ({signal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/extensions/activations/{activationId}/logs",
            {signal, params: {path: {workspaceId, activationId}, query: {limit: RECENT_LOG_LIMIT}}},
        )),
        retry: false,
    });
}

/** Refreshes every workspace extension view, including placements, after a change. */
export function useActivationRefresh(workspaceId: string): () => Promise<void> {
    const client = useQueryClient();

    return async (): Promise<void> => {
        await client.invalidateQueries({queryKey: workspaceExtensionsKey(workspaceId)});
    };
}
