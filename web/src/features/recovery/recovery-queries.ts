import {infiniteQueryOptions, queryOptions} from "@tanstack/react-query";

import {api, unwrap} from "@/api/client";

import {isActive} from "./recovery-state";

/* Backups of Runtime belong to the installation, whose events do not reach a workspace's feed. These queries poll. */

const RUN_PAGE = 20;

export const overviewQuery = queryOptions({
    queryKey: ["recovery", "overview"],
    queryFn: ({signal}) => unwrap(api.GET("/recovery", {signal})),
    refetchInterval: query => query.state.data?.destinations.some(({lastRun}) => isActive(lastRun)) === true
        ? 3000
        : 30_000,
});

export const historyQuery = infiniteQueryOptions({
    queryKey: ["recovery", "history"],
    queryFn: ({signal, pageParam}) => unwrap(api.GET("/recovery/backups", {
        signal,
        params: {query: {limit: RUN_PAGE, cursor: pageParam}},
    })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: page => page.nextCursor || undefined,
    refetchInterval: query => query.state.data?.pages[0]?.items.some(isActive) === true ? 3000 : 30_000,
});
