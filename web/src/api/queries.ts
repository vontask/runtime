/* eslint-disable @typescript-eslint/explicit-module-boundary-types -- Query options infer types from the schema. */
import {infiniteQueryOptions, keepPreviousData, queryOptions} from "@tanstack/react-query";

import {api, collect, isCode, PAGE_SIZE, settle, unwrap, type Schema} from "./client";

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

export const methodsQuery = queryOptions({
    queryKey: ["methods"],
    queryFn: ({signal}) => unwrap(api.GET("/sign-in-methods", {signal})),
});

/** The second factor that a sign-in in this browser still needs. Most visitors have none. */
export const challengeQuery = queryOptions({
    queryKey: ["challenge"],
    queryFn: ({signal}) => unwrap(api.GET("/sessions/challenge", {signal})),
    retry: false,
    gcTime: 0,
});

export const securityQuery = queryOptions({
    queryKey: ["security"],
    queryFn: ({signal}) => unwrap(api.GET("/me/security", {signal})),
});

export const fileSearchQuery = queryOptions({
    queryKey: ["file-search"],
    queryFn: ({signal}) => unwrap(api.GET("/me/file-search", {signal})),
});

export const sshKeysQuery = queryOptions({
    queryKey: ["ssh-keys"],
    queryFn: ({signal}) => unwrap(api.GET("/me/ssh-keys", {signal})),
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

/** What ordinary lists leave out: every scope that is archived or deleted. */
export function formerScopesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "scope", "former"],
        queryFn: async ({signal}) => {
            const scopes = await collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/scopes", {
                signal,
                params: {path: {workspaceId}, query: {limit, cursor, deleted: true}},
            })));

            return scopes.filter(scope => scope.archivedAt !== undefined);
        },
        staleTime: 30_000,
    });
}

export function scopeArchiveQuery(workspaceId: string, scopeId: string) {
    return queryOptions({
        queryKey: [workspaceId, "scope", "archive", scopeId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/archive", {
            signal,
            params: {path: {workspaceId, scopeId}},
        })),
        retry: false,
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

export function holdsQuery(
    workspaceId: string,
    filter: {readonly scopeId?: string; readonly instanceId?: string; readonly active?: boolean} = {},
) {
    return queryOptions({
        queryKey: [workspaceId, "hold", filter],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/holds", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor, ...filter}},
        }))),
    });
}

export function instanceQuery(workspaceId: string, instanceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "instance", "one", instanceId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}", {
            signal,
            params: {path: {workspaceId, instanceId}},
        })),
    });
}

const MEASURE_PERIOD = 30_000;

export interface UsageRange {
    readonly from?: string;
    readonly to?: string;
    readonly windowHours?: number;
    readonly bucket?: Schema<"UsageBucket">;
    readonly aggregate?: Schema<"UsageAggregation">;
}

/** Agents measure use on their own schedule and no event announces it, so an open page asks again. */
export function usageQuery(workspaceId: string, instanceId: string, range: UsageRange = {}) {
    return queryOptions({
        queryKey: [workspaceId, "instance", "usage", instanceId, range],
        queryFn: ({signal}) => {
            const {windowHours, ...rest} = range;

            const from: string | undefined = windowHours === undefined
                ? rest.from
                : new Date(Date.now() - windowHours * 3_600_000).toISOString();

            return unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}/usage", {
                signal,
                params: {
                    path: {workspaceId, instanceId},
                    query: {...rest, ...(from === undefined ? {} : {from})},
                },
            }));
        },
        refetchInterval: MEASURE_PERIOD,
    });
}

export interface MonitoringFilter {
    readonly scopeId?: string;
    readonly applicationId?: string;
    readonly environmentId?: string;
    readonly provider?: string;
    readonly label?: string;
    readonly limit?: number;
}

/** The same overview API serves the workspace, a group, an application, and the CLI. */
export function monitoringOverviewQuery(workspaceId: string, filter: MonitoringFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "monitoring", filter],
        initialPageParam: undefined as string | undefined,
        getNextPageParam: (last: {readonly nextCursor?: string}) => last.nextCursor || undefined,
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/monitoring/overview", {
            signal,
            params: {
                path: {workspaceId},
                query: {...filter, limit: filter.limit ?? 50, cursor: pageParam},
            },
        })),
    });
}

/** What the application publishes about itself, which its agent reads at an interval of its own. */
export function metricsQuery(workspaceId: string, instanceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "instance", "metrics", instanceId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}/metrics", {
            signal,
            params: {path: {workspaceId, instanceId}},
        })),
        refetchInterval: MEASURE_PERIOD,
    });
}

export function crashesQuery(workspaceId: string, instanceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "instance", "crashes", instanceId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}/crashes", {
            signal,
            params: {path: {workspaceId, instanceId}},
        })),
    });
}

export function retainedQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "retained"],
        queryFn: async ({signal}) => {
            let moved: Schema<"MovedData">[] = [];

            const items = await collect(async cursor => {
                const page = await unwrap(api.GET("/workspaces/{workspaceId}/retained-data", {
                    signal,
                    params: {path: {workspaceId}, query: {limit, cursor}},
                }));

                // Only the first page has what relocations left behind.
                moved = page.moved ?? moved;

                return page;
            });

            return {items, moved};
        },
    });
}

export function movedRetentionQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "retained", "movedRetention"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/retained-data/retention", {
            signal,
            params: {path: {workspaceId}},
        })),
    });
}

export function instanceMigrationsQuery(workspaceId: string, instanceId?: string) {
    return queryOptions({
        queryKey: [workspaceId, "instance", "migrations", instanceId ?? ""],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/instance-migrations", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor, instanceId}},
        }))),
    });
}

export function registriesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "registry"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/registries", {
            signal,
            params: {path: {workspaceId}},
        })),
    });
}

/*
 * Live files are read from the machine, and reading their content is recorded. These keys therefore stay outside the
 * workspace's, so that neither the event feed nor its polling while disconnected ever repeats such a request.
 */

export interface FileAddress {
    readonly path: string;
    /** Undefined addresses the live directory. */
    readonly volume?: string | undefined;
}

/** One instance can have 20 unfinished jobs, so these are always among the newest. */
const JOB_LIMIT = 25;

export function listingQuery(workspaceId: string, instanceId: string, {path, volume}: FileAddress) {
    return queryOptions({
        queryKey: ["live", workspaceId, instanceId, "listing", volume ?? "", path],
        refetchOnWindowFocus: false,
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}/files", {
            signal,
            params: {path: {workspaceId, instanceId}, query: {volume, ...(path === "" ? {} : {path})}},
        })),
        retry: false,
    });
}

/** Jobs are records of the control plane, but they follow the machine, so this page asks for them itself. */
export function fileJobsQuery(workspaceId: string, instanceId: string) {
    return queryOptions({
        queryKey: ["live", workspaceId, instanceId, "jobs"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/file-jobs", {
            signal,
            params: {path: {workspaceId}, query: {limit: JOB_LIMIT, instanceId}},
        })),
    });
}

export interface FileSearchFilter {
    readonly path: string;
    readonly volume?: string | undefined;
    readonly name?: string | undefined;
    readonly content?: string | undefined;
    readonly kind?: "file" | "folder" | undefined;
    readonly minSize?: number | undefined;
    readonly maxSize?: number | undefined;
    readonly modifiedAfter?: string | undefined;
    readonly modifiedBefore?: string | undefined;
    readonly managed?: boolean | undefined;
    readonly rendered?: boolean | undefined;
    readonly drifted?: boolean | undefined;
    readonly limit?: number | undefined;
    readonly options?: Schema<"FileSearchOptions"> | undefined;
}

export function searchFilesQuery(workspaceId: string, instanceId: string, filter: FileSearchFilter) {
    const {results, ...options} = filter.options ?? {};

    const query = {
        ...options,
        ...(results === undefined ? {} : {limit: results}),
        ...(filter.volume === undefined ? {} : {volume: filter.volume}),
        ...(filter.path === "" ? {} : {path: filter.path}),
        ...(filter.name ? {name: filter.name} : {}),
        ...(filter.content ? {content: filter.content} : {}),
        ...(filter.kind === undefined ? {} : {kind: filter.kind}),
        ...(filter.minSize === undefined ? {} : {minSize: filter.minSize}),
        ...(filter.maxSize === undefined ? {} : {maxSize: filter.maxSize}),
        ...(filter.modifiedAfter === undefined ? {} : {modifiedAfter: filter.modifiedAfter}),
        ...(filter.modifiedBefore === undefined ? {} : {modifiedBefore: filter.modifiedBefore}),
        ...(filter.managed === undefined ? {} : {managed: filter.managed}),
        ...(filter.rendered === undefined ? {} : {rendered: filter.rendered}),
        ...(filter.drifted === undefined ? {} : {drifted: filter.drifted}),
        ...(filter.limit === undefined ? {} : {limit: filter.limit}),
    };

    return queryOptions({
        queryKey: ["live", workspaceId, instanceId, "search", query],
        refetchOnWindowFocus: false,
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}/files/search", {
            signal,
            params: {path: {workspaceId, instanceId}, query},
        })),
        retry: false,
        gcTime: 0,
    });
}

export function instanceProtectedPathsQuery(workspaceId: string, instanceId: string) {
    return queryOptions({
        queryKey: ["live", workspaceId, instanceId, "protected-paths"],
        queryFn: ({signal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/instances/{instanceId}/protected-paths",
            {signal, params: {path: {workspaceId, instanceId}}},
        )),
        retry: false,
    });
}

export function textQuery(workspaceId: string, instanceId: string, {path, volume}: FileAddress) {
    return queryOptions({
        queryKey: ["live", workspaceId, instanceId, "text", volume ?? "", path],
        refetchOnWindowFocus: false,
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/instances/{instanceId}/files/text", {
            signal,
            params: {path: {workspaceId, instanceId}, query: {path, volume}},
        })),
        retry: false,
        staleTime: Infinity,
        gcTime: 0,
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

/** The published variables that refer to a secret, as far as the reader may see them. */
export function referencesQuery(workspaceId: string, secretId: string) {
    return queryOptions({
        queryKey: [workspaceId, "secret", secretId, "variables"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/secrets/{secretId}/variables",
            {signal, params: {path: {workspaceId, secretId}, query: {limit, cursor}}},
        ))),
    });
}

/** What a conversion affects. Its confirmation covers exactly this answer, so it is not kept or refreshed silently. */
export function conversionQuery(workspaceId: string, body: Schema<"ConversionPreviewCreate">) {
    return queryOptions({
        queryKey: [workspaceId, "conversion", body],
        queryFn: ({signal}) => unwrap(api.POST("/workspaces/{workspaceId}/variables/conversions/preview", {
            signal,
            params: {path: {workspaceId}},
            body,
        })),
        gcTime: 0,
        retry: false,
        staleTime: Infinity,
    });
}

const VERIFICATION_PERIOD = 3000;

/** Whether the server still verifies a version or looks for credentials in it. */
function isChecking({verification, examination, available}: Schema<"AssetVersion">): boolean {
    return verification === "declared" || (available && examination === "pending");
}

export function assetsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "asset"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/assets", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
        refetchInterval: ({state}) => state.data?.some(({latest}) => isChecking(latest)) === true
            && VERIFICATION_PERIOD,
    });
}

export function assetVersionsQuery(workspaceId: string, assetId: string) {
    return queryOptions({
        queryKey: [workspaceId, "asset", assetId, "versions"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/assets/{assetId}/versions",
            {signal, params: {path: {workspaceId, assetId}, query: {limit, cursor}}},
        ))),
        refetchInterval: ({state}) => state.data?.some(isChecking) === true
            && VERIFICATION_PERIOD,
    });
}

export interface TransferFilter {
    /** Without a state only unfinished transfers are listed. */
    readonly state: readonly Schema<"TransferState">[];
}

export function transfersQuery(workspaceId: string, {state}: TransferFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "transfer", "list", state],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/transfers", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, state: [...state]}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

/** The newest transfers of one instance, including finished ones. */
export function instanceTransfersQuery(workspaceId: string, instanceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "transfer", "instance", instanceId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/transfers", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, instanceId, finished: true}},
        })),
    });
}

export function templatesQuery(workspaceId: string, archived = false) {
    return queryOptions({
        queryKey: [workspaceId, "template", "list", archived],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/templates", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor, archived}},
        }))),
    });
}

export function templateQuery(workspaceId: string, templateId: string) {
    return queryOptions({
        queryKey: [workspaceId, "template", templateId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/templates/{templateId}", {
            signal,
            params: {path: {workspaceId, templateId}},
        })),
    });
}

export function templateVersionsQuery(workspaceId: string, templateId: string) {
    return queryOptions({
        queryKey: [workspaceId, "template", templateId, "versions"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/templates/{templateId}/versions",
            {signal, params: {path: {workspaceId, templateId}, query: {limit, cursor}}},
        ))),
    });
}

/** A version never changes, so it is read once. */
export function templateVersionQuery(workspaceId: string, templateId: string, version: number) {
    return queryOptions({
        queryKey: [workspaceId, "history", "template", templateId, version],
        queryFn: ({signal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/templates/{templateId}/versions/{version}",
            {signal, params: {path: {workspaceId, templateId, version}}},
        )),
        staleTime: Infinity,
    });
}

export function templateUsesQuery(workspaceId: string, templateId: string) {
    return queryOptions({
        queryKey: [workspaceId, "template", templateId, "uses"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/templates/{templateId}/uses",
            {signal, params: {path: {workspaceId, templateId}, query: {limit, cursor}}},
        ))),
    });
}

export function contentRetentionQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "content-retention"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/retention", {
            signal,
            params: {path: {workspaceId}},
        })),
    });
}

export function retentionPreviewQuery(workspaceId: string, rule: Schema<"ContentRetention">) {
    return queryOptions({
        queryKey: [workspaceId, "content-retention", "preview", rule],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/retention/preview", {
            signal,
            params: {path: {workspaceId}, query: rule},
        })),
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

export interface AccessFilter {
    readonly subjectId?: string | undefined;
    readonly role?: string | undefined;
    readonly permission?: Schema<"Permission"> | undefined;
    readonly scopeId?: string | undefined;
    readonly groupId?: string | undefined;
    readonly instanceId?: string | undefined;
    readonly environmentId?: string | undefined;
    readonly origin?: Schema<"AccessOrigin"> | undefined;
}

export function accessOverviewQuery(workspaceId: string, filter: AccessFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "grant", "access-overview", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/access/overview", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

export function selfAccessQuery(workspaceId: string, filter: AccessFilter) {
    const {subjectId: _subjectId, ...rest} = filter;

    return infiniteQueryOptions({
        queryKey: [workspaceId, "grant", "access-self", rest],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/access/self", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...rest}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

export function accessSummaryQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "grant", "access-summary"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/access/summary", {
            signal,
            params: {path: {workspaceId}},
        })),
    });
}

export function groupQuery(workspaceId: string, scopeId: string) {
    return queryOptions({
        queryKey: [workspaceId, "group", "contents", scopeId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/contents", {
            signal,
            params: {path: {workspaceId, scopeId}},
        })),
    });
}

export function groupMembersQuery(workspaceId: string, scopeId: string, relation?: Schema<"GroupRelation">) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "group", "members", scopeId, relation],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/members", {
            signal,
            params: {path: {workspaceId, scopeId}, query: {limit: HISTORY_SIZE, cursor: pageParam, relation}},
        })),
        ...paging,
    });
}

/** The first members of a group, for a tree. The group's own page lists all of them. */
export function groupEntriesQuery(workspaceId: string, scopeId: string, relation?: Schema<"GroupRelation">) {
    return queryOptions({
        queryKey: [workspaceId, "group", "entries", scopeId, relation],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/members", {
            signal,
            params: {path: {workspaceId, scopeId}, query: {limit, relation}},
        })),
        staleTime: 30_000,
    });
}

/** The groups that something is included in, which its home is not one of. */
export function includingGroupsQuery(workspaceId: string, scopeId: string) {
    return queryOptions({
        queryKey: [workspaceId, "group", "including", scopeId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/groups", {
            signal,
            params: {path: {workspaceId, scopeId}, query: {limit}},
        })),
    });
}

export function groupInstancesQuery(workspaceId: string, scopeId: string, search: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "group", "instances", scopeId, search],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/instances", {
            signal,
            params: {
                path: {workspaceId, scopeId},
                query: {limit: HISTORY_SIZE, cursor: pageParam, search: search === "" ? undefined : search},
            },
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

/** Every way in which an instance belongs to a group. */
export function provenanceQuery(workspaceId: string, scopeId: string, instanceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "group", "provenance", scopeId, instanceId],
        queryFn: ({signal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/scopes/{scopeId}/instances/{instanceId}",
            {signal, params: {path: {workspaceId, scopeId, instanceId}}},
        )),
    });
}

/** What a change to a group's members would do, without making it. */
export function groupPreviewQuery(workspaceId: string, scopeId: string, update: Schema<"GroupUpdate">) {
    return queryOptions({
        queryKey: [workspaceId, "group", "preview", scopeId, update],
        queryFn: ({signal}) => unwrap(api.POST("/workspaces/{workspaceId}/scopes/{scopeId}/contents/preview", {
            signal,
            params: {path: {workspaceId, scopeId}},
            body: update,
        })),
        retry: false,
    });
}

export function moveAccessQuery(workspaceId: string, scopeId: string, parentId: string) {
    return queryOptions({
        queryKey: [workspaceId, "group", "move", scopeId, parentId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/move/access", {
            signal,
            params: {path: {workspaceId, scopeId}, query: {parentId}},
        })),
        retry: false,
    });
}

export function accessRequestsQuery(workspaceId: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "instance_access"],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/instance-access-requests", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, state: "waiting"}},
        })),
        ...paging,
    });
}

export function instanceGrantsQuery(workspaceId: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "instance_grant"],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/instance-grants", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam}},
        })),
        ...paging,
    });
}

/** Resolves a selection into the instances that a bulk operation would act on. */
export function bulkPreviewQuery(workspaceId: string, selection: Schema<"BulkSelection">, search: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "bulk_operation", "preview", selection, search],
        queryFn: ({signal, pageParam}) => unwrap(api.POST("/workspaces/{workspaceId}/bulk-operations/preview", {
            signal,
            params: {path: {workspaceId}},
            body: {
                selection,
                limit: HISTORY_SIZE,
                ...(search === "" ? {} : {search}),
                ...(pageParam === undefined ? {} : {cursor: pageParam}),
            },
        })),
        ...paging,
        placeholderData: keepPreviousData,
        retry: false,
    });
}

export function bulkOperationsQuery(workspaceId: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "bulk_operation", "list"],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/bulk-operations", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam}},
        })),
        ...paging,
    });
}

export function bulkOperationQuery(workspaceId: string, bulkId: string) {
    return queryOptions({
        queryKey: [workspaceId, "bulk_operation", "one", bulkId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/bulk-operations/{bulkId}", {
            signal,
            params: {path: {workspaceId, bulkId}},
        })),
    });
}

export interface ResultFilter {
    readonly state?: Schema<"BulkResultState"> | undefined;
    readonly search?: string | undefined;
}

export function bulkResultsQuery(workspaceId: string, bulkId: string, filter: ResultFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "bulk_operation", "results", bulkId, filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/bulk-operations/{bulkId}/results",
            {
                signal,
                params: {path: {workspaceId, bulkId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
            },
        )),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

export function rolesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "role"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/roles", {
            signal,
            params: {path: {workspaceId}},
        })),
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

/** What stands between a draft and its publication, before anyone tries. */
export function readinessQuery(workspaceId: string, draftId: string) {
    return queryOptions({
        queryKey: [workspaceId, "draft", "readiness", draftId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/drafts/{draftId}/readiness", {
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

export interface MoveRequest {
    readonly scopeId: string;
    readonly parentId: string;
}

export function movePreviewQuery(workspaceId: string, {scopeId, parentId}: MoveRequest) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "scope", "preview", scopeId, parentId],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/move/preview", {
            signal,
            params: {path: {workspaceId, scopeId}, query: {parentId, limit, cursor: pageParam}},
        })),
        ...paging,
    });
}

export function moveDiffQuery(workspaceId: string, {scopeId, parentId}: MoveRequest, request: DiffRequest) {
    return queryOptions({
        queryKey: [workspaceId, "scope", "diff", scopeId, parentId, request],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/scopes/{scopeId}/move/diff", {
            signal,
            params: {path: {workspaceId, scopeId}, query: {parentId, ...request}},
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

export interface ProposalFilter {
    readonly state?: Schema<"ProposalState"> | undefined;
    readonly draftId?: string | undefined;
    /** Also asks whether each open proposal is ready, which takes the server longer. */
    readonly readiness?: boolean | undefined;
}

export function proposalsQuery(workspaceId: string, filter: ProposalFilter = {}) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "proposal", "list", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/proposals", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

export function proposalQuery(workspaceId: string, proposalId: string) {
    return queryOptions({
        queryKey: [workspaceId, "proposal", "one", proposalId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/proposals/{proposalId}", {
            signal,
            params: {path: {workspaceId, proposalId}},
        })),
    });
}

export function decisionsQuery(workspaceId: string, proposalId: string) {
    return queryOptions({
        queryKey: [workspaceId, "proposal", "decisions", proposalId],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/proposals/{proposalId}/decisions",
            {signal, params: {path: {workspaceId, proposalId}, query: {limit, cursor}}},
        ))),
    });
}

export function approvalQuery(workspaceId: string, deploymentId: string) {
    return queryOptions({
        queryKey: [workspaceId, "deployment", "approval", deploymentId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/deployments/{deploymentId}/approval", {
            signal,
            params: {path: {workspaceId, deploymentId}},
        })),
    });
}

export function policiesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "policy", "list"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/policies", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
    });
}

export function policyHistoryQuery(workspaceId: string, policyId: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "policy", "versions", policyId],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/policies/{policyId}/versions", {
            signal,
            params: {path: {workspaceId, policyId}, query: {limit: HISTORY_SIZE, cursor: pageParam}},
        })),
        ...paging,
    });
}

export interface PolicyPlace {
    readonly kind: Schema<"PolicyKind">;
    readonly scopeId: string;
    /** Undefined asks about every environment. */
    readonly environmentId?: string | undefined;
    /** Only loop policies can be limited to an instance. */
    readonly instanceId?: string | undefined;
    readonly path?: string | undefined;
}

export function effectivePolicyQuery(workspaceId: string, place: PolicyPlace) {
    return queryOptions({
        queryKey: [workspaceId, "policy", "effective", place],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/effective-policy", {
            signal,
            params: {path: {workspaceId}, query: place},
        })),
        placeholderData: keepPreviousData,
    });
}

/** What Loop and discovery lists can be limited to. */
export interface LoopPlace {
    /** An application, or everything that lives in a group. */
    readonly scopeId?: string | undefined;
    /** Everything in a group, with the members that it includes from elsewhere. */
    readonly groupId?: string | undefined;
    readonly environmentId?: string | undefined;
    readonly instanceId?: string | undefined;
}

export interface LiveFilter extends LoopPlace {
    readonly state?: readonly Schema<"LoopState">[] | undefined;
    readonly path?: string | undefined;
    readonly open?: boolean | undefined;
}

/** Most transitions of a live change announce no event, so an open page asks again. */
const LOOP_PERIOD = 20_000;

function spreadStates<State>(states: readonly State[] | undefined): {state?: State[]} {
    return states === undefined ? {} : {state: [...states]};
}

export function liveChangesQuery(workspaceId: string, {state, ...filter}: LiveFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "loop", "changes", filter, state],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/loop/changes", {
            signal,
            params: {
                path: {workspaceId},
                query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter, ...spreadStates(state)},
            },
        })),
        ...paging,
        placeholderData: keepPreviousData,
        refetchInterval: LOOP_PERIOD,
    });
}

export const DECISION_LIMIT = 100;

/** The newest changes that need a person, of which the navigation shows the number. */
export function undecidedQuery(workspaceId: string, state: readonly Schema<"LoopState">[]) {
    return queryOptions({
        queryKey: [workspaceId, "loop", "undecided", state],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/loop/changes", {
            signal,
            params: {path: {workspaceId}, query: {limit: DECISION_LIMIT, state: [...state]}},
        })),
        refetchInterval: 3 * LOOP_PERIOD,
    });
}

export function liveChangeQuery(workspaceId: string, changeId: string) {
    return queryOptions({
        queryKey: [workspaceId, "loop", "change", changeId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/loop/changes/{loopChangeId}", {
            signal,
            params: {path: {workspaceId, loopChangeId: changeId}},
        })),
        refetchInterval: LOOP_PERIOD,
    });
}

/** The credentials of a change that stayed on the machine, without anything about their values. */
export function liveCredentialsQuery(workspaceId: string, changeId: string) {
    return queryOptions({
        queryKey: [workspaceId, "loop", "credentials", changeId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/loop/changes/{loopChangeId}/credentials", {
            signal,
            params: {path: {workspaceId, loopChangeId: changeId}},
        })),
        refetchInterval: LOOP_PERIOD,
    });
}

/** Every open change of one path, which shows how the instances of an application differ. */
export function siblingsQuery(workspaceId: string, {applicationId, environmentId, path}: Schema<"LoopChange">) {
    return queryOptions({
        queryKey: [workspaceId, "loop", "siblings", applicationId, environmentId, path],
        queryFn: async ({signal}) => {
            const items = await collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/loop/changes", {
                signal,
                params: {
                    path: {workspaceId},
                    query: {limit, cursor, scopeId: applicationId, environmentId, path, open: true},
                },
            })));

            // The API looks for paths that contain the text.
            return items.filter(item => item.path === path);
        },
    });
}

export interface TargetFilter extends Omit<LoopPlace, "instanceId"> {
    readonly suspended?: boolean | undefined;
}

export function loopTargetsQuery(workspaceId: string, filter: TargetFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "loop", "targets", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/loop/targets", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
        refetchInterval: LOOP_PERIOD,
    });
}

export interface EventFilter extends Filter {
    readonly changeId?: string | undefined;
}

export function loopEventsQuery(workspaceId: string, filter: EventFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "loop", "events", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/loop/events", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
    });
}

export interface DiscoveryFilter extends LoopPlace {
    readonly state?: readonly Schema<"DiscoveredState">[] | undefined;
    readonly adoption?: readonly Schema<"DiscoveredAdoptionState">[] | undefined;
    readonly path?: string | undefined;
}

export function discoveredFilesQuery(workspaceId: string, {state, adoption, ...filter}: DiscoveryFilter) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "discovery", "files", filter, state, adoption],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/discovery/files", {
            signal,
            params: {
                path: {workspaceId},
                query: {
                    limit: HISTORY_SIZE,
                    cursor: pageParam,
                    ...filter,
                    ...spreadStates(state),
                    ...(adoption !== undefined && {adoption: [...adoption]}),
                },
            },
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

/** Reading collected content is recorded, so nothing but opening a preview may ask for it. */
export function discoveredTextQuery(workspaceId: string, fileId: string) {
    return queryOptions({
        queryKey: ["live", workspaceId, "discovery", fileId],
        refetchOnWindowFocus: false,
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/discovery/files/{fileId}/content", {
            signal,
            params: {path: {workspaceId, fileId}},
        })),
        retry: false,
        staleTime: Infinity,
        gcTime: 0,
    });
}

export function inventoriesQuery(workspaceId: string, place: LoopPlace) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "discovery", "inventories", place],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/discovery/inventories", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...place}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

export interface AuditFilter {
    readonly principalId?: string | undefined;
    readonly resourceId?: string | undefined;
    readonly actorKind?: Schema<"ActorKind"> | undefined;
    readonly action?: string | undefined;
    readonly outcome?: Schema<"AuditOutcome"> | undefined;
    readonly scopeId?: string | undefined;
    /** A group with everything in it, also what it only includes. */
    readonly groupId?: string | undefined;
    readonly instanceId?: string | undefined;
    readonly environmentId?: string | undefined;
    readonly requestId?: string | undefined;
    /** The earliest time to include. */
    readonly from?: string | undefined;
    /** The first time to exclude. */
    readonly to?: string | undefined;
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

/** Records of actions that belong to no workspace, such as sign-ins. Only installation administrators may read them. */
export function installationAuditsQuery(filter: AuditFilter = {}) {
    const {scopeId: _scope, groupId: _group, instanceId: _instance, environmentId: _environment, ...query} = filter;

    return infiniteQueryOptions({
        queryKey: ["installation", "audit", query],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/audit", {
            signal,
            params: {query: {limit: HISTORY_SIZE, cursor: pageParam, ...query}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

/** Undefined names the installation's own chain. */
export type Chain = string | undefined;

export function retentionQuery(chain: Chain) {
    return queryOptions({
        queryKey: [chain ?? "installation", "retention"],
        queryFn: ({signal}) => chain === undefined
            ? unwrap(api.GET("/audit/retention", {signal}))
            : unwrap(api.GET("/workspaces/{workspaceId}/audit/retention", {
                signal,
                params: {path: {workspaceId: chain}},
            })),
    });
}

export function checkpointQuery(chain: Chain) {
    return queryOptions({
        queryKey: [chain ?? "installation", "audit", "checkpoint"],
        queryFn: ({signal}) => chain === undefined
            ? unwrap(api.GET("/audit/checkpoint", {signal}))
            : unwrap(api.GET("/workspaces/{workspaceId}/audit/checkpoint", {
                signal,
                params: {path: {workspaceId: chain}},
            })),
        retry: false,
    });
}

export const auditHealthQuery = queryOptions({
    queryKey: ["installation", "health"],
    queryFn: ({signal}) => unwrap(api.GET("/audit/health", {signal})),
});

export const auditKeyQuery = queryOptions({
    queryKey: ["installation", "key"],
    queryFn: ({signal}) => unwrap(api.GET("/audit/key", {signal})),
    staleTime: Infinity,
});

export function mappingsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "group_mapping"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/group-mappings", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
    });
}

export const providersQuery = queryOptions({
    queryKey: ["installation", "providers"],
    queryFn: ({signal}) => unwrap(api.GET("/identity-providers", {signal})),
});

export const usersQuery = queryOptions({
    queryKey: ["installation", "users"],
    queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/users", {
        signal,
        params: {query: {limit, cursor}},
    }))),
});

export const keysQuery = queryOptions({
    queryKey: ["installation", "master-keys"],
    queryFn: ({signal}) => unwrap(api.GET("/master-keys", {signal})),
});

export interface WorkflowFilter {
    readonly scopeId?: string | undefined;
    readonly enabled?: boolean | undefined;
}

export function workflowsQuery(workspaceId: string, filter: WorkflowFilter = {}) {
    return queryOptions({
        queryKey: [workspaceId, "workflow", "definitions", filter],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/workflows", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor, ...filter}},
        }))),
    });
}

export function workflowQuery(workspaceId: string, workflowId: string) {
    return queryOptions({
        queryKey: [workspaceId, "workflow", "one", workflowId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/workflows/{workflowId}", {
            signal,
            params: {path: {workspaceId, workflowId}},
        })),
    });
}

export interface WorkflowRunFilter {
    readonly workflowId?: string | undefined;
    readonly instanceId?: string | undefined;
    readonly state?: Schema<"WorkflowRunState"> | undefined;
}

export function workflowRunsQuery(workspaceId: string, filter: WorkflowRunFilter = {}) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "workflow", "runs", filter],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/workflow-runs", {
            signal,
            params: {path: {workspaceId}, query: {limit: HISTORY_SIZE, cursor: pageParam, ...filter}},
        })),
        ...paging,
        placeholderData: keepPreviousData,
    });
}

export function workflowRunQuery(workspaceId: string, runId: string) {
    return queryOptions({
        queryKey: [workspaceId, "workflow", "run", runId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/workflow-runs/{runId}", {
            signal,
            params: {path: {workspaceId, runId}},
        })),
    });
}

export function workflowSchedulesQuery(workspaceId: string, workflowId: string) {
    return queryOptions({
        queryKey: [workspaceId, "workflow", "schedules", workflowId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/workflows/{workflowId}/schedules", {
            signal,
            params: {path: {workspaceId, workflowId}},
        })),
    });
}

export function workflowNextRunsQuery(workspaceId: string, scheduleId: string, count: number) {
    return queryOptions({
        queryKey: [workspaceId, "workflow", "next-runs", scheduleId, count],
        queryFn: ({signal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/workflow-schedules/{scheduleId}/next-runs",
            {signal, params: {path: {workspaceId, scheduleId}, query: {count}}},
        )),
    });
}

export function destinationsQuery(chain: Chain) {
    return queryOptions({
        queryKey: [chain ?? "installation", "destination"],
        queryFn: ({signal}) => chain === undefined
            ? unwrap(api.GET("/audit/destinations", {signal}))
            : unwrap(api.GET("/workspaces/{workspaceId}/audit/destinations", {
                signal,
                params: {path: {workspaceId: chain}},
            })),
    });
}

export interface BackupFilter {
    readonly instanceId?: string;
    readonly scopeId?: string;
    readonly state?: "creating" | "uploading" | "verifying" | "available" | "failed" | "deleting";
    readonly protected?: boolean;
}

export function backupsQuery(workspaceId: string, filter: BackupFilter = {}) {
    return queryOptions({
        queryKey: [workspaceId, "backup", "list", filter],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/backups", {
            signal,
            params: {path: {workspaceId}, query: {limit, cursor, ...filter}},
        }))),
    });
}

export function backupSummaryQuery(
    workspaceId: string,
    filter: {readonly instanceId?: string; readonly scopeId?: string} = {},
) {
    return queryOptions({
        queryKey: [workspaceId, "backup", "summary", filter],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/backups/summary", {
            signal,
            params: {path: {workspaceId}, query: filter},
        })),
    });
}

export function backupPoliciesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "backup", "policy"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/backup-policies", {
            signal,
            params: {path: {workspaceId}},
        })).then(page => page.items),
    });
}

export function backupExemptionsQuery(workspaceId: string, policyId: string) {
    return queryOptions({
        queryKey: [workspaceId, "backup", "exemption", policyId],
        queryFn: ({signal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/backup-policies/{backupPolicyId}/exemptions",
            {signal, params: {path: {workspaceId, backupPolicyId: policyId}}},
        )).then(page => page.items),
    });
}

export function restoresQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "backup", "restore"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/restores", {
            signal,
            params: {path: {workspaceId}},
        })).then(page => page.items),
    });
}

export function backupBatchesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "backup", "batch"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/backup-batches", {
            signal,
            params: {path: {workspaceId}},
        })).then(page => page.items),
    });
}

export function importProfilesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "import_profile", "list"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/import-profiles", {
            signal, params: {path: {workspaceId}},
        })),
    });
}

export function importSourcesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "import_profile", "source"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/import-sources", {
            signal, params: {path: {workspaceId}},
        })).then(list => list.items),
    });
}

export function panelConnectionsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "panel_connection", "list"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/panel-connections", {
            signal, params: {path: {workspaceId}},
        })),
        retry: false,
    });
}

export function panelImportsQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "panel_import", "list"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/panel-imports", {
            signal, params: {path: {workspaceId}, query: {limit, cursor}},
        }))),
        retry: false,
    });
}

export function panelImportQuery(workspaceId: string, importId: string) {
    return queryOptions({
        queryKey: [workspaceId, "panel_import", importId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/panel-imports/{panelImportId}", {
            signal, params: {path: {workspaceId, panelImportId: importId}},
        })),
        refetchInterval: query => {
            const state = query.state.data?.state;

            return state === "queued" || state === "running" ? 1000 : false;
        },
    });
}

export function panelImportItemsQuery(workspaceId: string, importId: string) {
    return queryOptions({
        queryKey: [workspaceId, "panel_import", importId, "items"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/panel-imports/{panelImportId}/items",
            {signal, params: {path: {workspaceId, panelImportId: importId}, query: {limit, cursor}}},
        ))),
        refetchInterval: query => {
            const list = query.state.data;

            return list === undefined ? false : 1500;
        },
    });
}

/**
 * Failed attempts are announced only from the third, and a recovery that waits for something is not announced at all,
 * so both have to be read again while they work.
 */
const MIRROR_PERIOD = 5_000;

function isWorking(state: Schema<"MirrorRecovery">["state"] | undefined): boolean {
    return state === "queued" || state === "running";
}

/** Null while the workspace has no mirror, which the API answers with `not_found`. */
export function mirrorQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "mirror"],
        queryFn: async ({signal}): Promise<Schema<"Mirror"> | null> => {
            try {
                return await unwrap(api.GET("/workspaces/{workspaceId}/mirror", {
                    signal, params: {path: {workspaceId}},
                }));
            } catch (exception) {
                if (isCode(exception, "not_found")) {
                    return null;
                }

                throw exception;
            }
        },
        refetchInterval: ({state: {data}}) => data?.state === "pending" || data?.state === "failing"
            ? MIRROR_PERIOD
            : false,
    });
}

export function mirrorOmissionsQuery(workspaceId: string) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "mirror", "withheld"],
        queryFn: ({signal, pageParam}) => unwrap(api.GET("/workspaces/{workspaceId}/mirror/withheld", {
            signal, params: {path: {workspaceId}, query: {limit, cursor: pageParam}},
        })),
        ...paging,
    });
}

export function mirrorRecoveriesQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "mirror_recovery", "list"],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/mirror-recoveries", {
            signal, params: {path: {workspaceId}, query: {limit: HISTORY_SIZE}},
        })),
        refetchInterval: ({state: {data}}) => data?.items.some(({state}) => isWorking(state)) === true
            ? MIRROR_PERIOD
            : false,
    });
}

export function mirrorRecoveryQuery(workspaceId: string, recoveryId: string) {
    return queryOptions({
        queryKey: [workspaceId, "mirror_recovery", recoveryId],
        queryFn: ({signal}) => unwrap(api.GET("/workspaces/{workspaceId}/mirror-recoveries/{recoveryId}", {
            signal, params: {path: {workspaceId, recoveryId}},
        })),
        refetchInterval: ({state: {data}}) => isWorking(data?.state) ? MIRROR_PERIOD : false,
    });
}

export function mirrorItemsQuery(
    workspaceId: string,
    recoveryId: string,
    status: Schema<"MirrorRecoveryItemStatus"> | undefined,
) {
    return infiniteQueryOptions({
        queryKey: [workspaceId, "mirror_recovery", recoveryId, "items", status ?? "all"],
        queryFn: ({signal, pageParam}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/mirror-recoveries/{recoveryId}/items",
            {signal, params: {path: {workspaceId, recoveryId}, query: {status, limit, cursor: pageParam}}},
        )),
        ...paging,
    });
}
