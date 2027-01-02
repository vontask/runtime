import {useInfiniteQuery} from "@tanstack/react-query";
import {useEffect, useMemo} from "react";

import type {Schema} from "@/api/client";
import {monitoringOverviewQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";

/** The most members that the server returns in one page. */
const LIMIT = 200;

const PERIOD = 30_000;

/** The latest measurement of every visible instance. Undefined until the first of them arrive. */
export function useInstanceUsage(
    environmentId: string | undefined,
): ReadonlyMap<string, Schema<"Usage">> | undefined {
    const {id} = useWorkspace();

    const {data, hasNextPage, isFetching, isError, fetchNextPage} = useInfiniteQuery({
        ...monitoringOverviewQuery(id, {environmentId, limit: LIMIT}),
        refetchInterval: PERIOD,
    });

    useEffect(() => {
        if (hasNextPage && !isFetching && !isError) {
            void fetchNextPage();
        }
    }, [hasNextPage, isFetching, isError, fetchNextPage]);

    return useMemo(() => data === undefined
        ? undefined
        : new Map(data.pages.flatMap(page => page.members).map(member => [member.instanceId, member.usage])), [data]);
}
