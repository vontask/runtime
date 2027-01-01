/* eslint-disable @typescript-eslint/explicit-module-boundary-types -- Query options infer types from the schema. */
import {infiniteQueryOptions, queryOptions} from "@tanstack/react-query";

import {api, collect, PAGE_SIZE, unwrap, type Schema} from "@/api/client";

import {hasEnded, pollPeriod} from "./update-state";

/*
 * Updates belong to the installation, and their events carry no details, so these queries poll. Replacing the server
 * makes requests fail for a while. Polling continues through that, and the last answer stays on screen.
 */

const RUN_PAGE = 20;

const paging = {
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page: {readonly nextCursor?: string}) => page.nextCursor || undefined,
};

export const overviewQuery = queryOptions({
    queryKey: ["updates", "overview"],
    queryFn: ({signal}) => unwrap(api.GET("/updates", {signal})),
    refetchInterval: query => pollPeriod(query.state.data?.activeRun, query.state.error),
});

export const settingsQuery = queryOptions({
    queryKey: ["updates", "settings"],
    queryFn: ({signal}) => unwrap(api.GET("/updates/settings", {signal})),
});

export function releaseQuery(releaseVersion: string) {
    return queryOptions({
        queryKey: ["updates", "release", releaseVersion],
        queryFn: ({signal}) => unwrap(api.GET("/updates/releases/{releaseVersion}", {
            signal,
            params: {path: {releaseVersion}},
        })),
    });
}

export const agentsQuery = queryOptions({
    queryKey: ["updates", "agents"],
    queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/updates/agents", {
        signal,
        params: {query: {limit: PAGE_SIZE, cursor}},
    }))),
    refetchInterval: 30_000,
});

export const historyQuery = infiniteQueryOptions({
    queryKey: ["updates", "history"],
    queryFn: ({signal, pageParam}) => unwrap(api.GET("/updates/runs", {
        signal,
        params: {query: {limit: RUN_PAGE, cursor: pageParam}},
    })),
    ...paging,
    refetchInterval: 30_000,
});

export function runQuery(runId: string) {
    return queryOptions({
        queryKey: ["updates", "run", runId],
        queryFn: ({signal}) => unwrap(api.GET("/updates/runs/{runId}", {signal, params: {path: {runId}}})),
        refetchInterval: query => {
            const run: Schema<"UpdateRun"> | undefined = query.state.data;
            const settled: boolean = run !== undefined && hasEnded(run.state) && query.state.error === null;

            return settled ? false : pollPeriod(run, query.state.error);
        },
    });
}

export function resultsQuery(runId: string, live: boolean) {
    return queryOptions({
        queryKey: ["updates", "run", runId, "agents", live],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/updates/runs/{runId}/agents", {
            signal,
            params: {path: {runId}, query: {limit: PAGE_SIZE, cursor}},
        }))),
        refetchInterval: live ? 3000 : false,
    });
}

export function stepsQuery(runId: string, live: boolean) {
    return queryOptions({
        queryKey: ["updates", "run", runId, "steps", live],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/updates/runs/{runId}/steps", {
            signal,
            params: {path: {runId}, query: {limit: PAGE_SIZE, cursor}},
        }))),
        refetchInterval: live ? 3000 : false,
    });
}
