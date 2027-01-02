/* eslint-disable @typescript-eslint/explicit-module-boundary-types -- Query options infer types from the schema. */
import {api, collect, PAGE_SIZE, unwrap, type Schema} from "@/api/client";

export type Datastore = Schema<"Datastore">;
export type DatastoreOutput = Schema<"DatastoreOutput">;
export type OperationAction = NonNullable<Schema<"DatastoreOperationCreate">["action"]>;

const limit = PAGE_SIZE;

export function datastoresQuery(workspaceId: string) {
    return {
        queryKey: [workspaceId, "datastore"] as const,
        queryFn: ({signal}: {signal: AbortSignal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/datastores",
            {signal, params: {path: {workspaceId}, query: {limit, cursor}}},
        ))),
    };
}

export function outputsQuery(workspaceId: string, datastoreId: string) {
    return {
        queryKey: [workspaceId, "datastore", datastoreId, "outputs"] as const,
        queryFn: ({signal}: {signal: AbortSignal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/outputs",
            {signal, params: {path: {workspaceId, datastoreId}}},
        )).then(result => result.items),
    };
}

export function bindingsQuery(workspaceId: string, datastoreId: string) {
    return {
        queryKey: [workspaceId, "datastore", datastoreId, "bindings"] as const,
        queryFn: ({signal}: {signal: AbortSignal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/bindings",
            {signal, params: {path: {workspaceId, datastoreId}, query: {limit, cursor}}},
        ))),
    };
}

export function operationsQuery(workspaceId: string, datastoreId: string) {
    return {
        queryKey: [workspaceId, "datastore", datastoreId, "operations"] as const,
        queryFn: ({signal}: {signal: AbortSignal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/operations",
            {signal, params: {path: {workspaceId, datastoreId}, query: {limit, cursor}}},
        ))),
    };
}
