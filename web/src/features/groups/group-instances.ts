import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {useEffect, useMemo} from "react";

import {listApplications, reachesIncluded, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {groupInstancesQuery, instancesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";

type Instance = Schema<"Instance">;
type Member = Schema<"GroupInstance">;

export interface GroupInstances {
    /** Undefined until both the instances and their membership are known. */
    readonly data: readonly Instance[] | undefined;
    readonly error: Error | null;
    readonly refetch: () => unknown;
    /** How each instance belongs to the group. Empty where everything lives in it. */
    readonly members: ReadonlyMap<string, Member>;
    /** The group also holds instances that the reader may not see. */
    readonly incomplete: boolean;
}

/** The instances that live in a group or are included in it, in the environment being viewed. */
export function useGroupInstances(node: ScopeNode): GroupInstances {
    const {id, environment} = useWorkspace();
    const mixed: boolean = reachesIncluded(node);
    const instances = useQuery(instancesQuery(id, {environmentId: environment?.id}));
    const membership = useInfiniteQuery({...groupInstancesQuery(id, node.scope.id, ""), enabled: mixed});
    const {data: listed, hasNextPage, isFetching, isError, fetchNextPage} = membership;

    useEffect(() => {
        if (hasNextPage && !isFetching && !isError) {
            void fetchNextPage();
        }
    }, [hasNextPage, isFetching, isError, fetchNextPage]);

    const members: ReadonlyMap<string, Member> = useMemo(
        () => new Map((listed?.pages ?? []).flatMap(page => page.items).map(item => [item.instanceId, item])),
        [listed],
    );

    const data: readonly Instance[] | undefined = useMemo(() => {
        const homes = new Set(listApplications(node).map(({scope}) => scope.id));

        return mixed && listed === undefined
            ? undefined
            : instances.data?.filter(instance => homes.has(instance.applicationId) || members.has(instance.id));
    }, [node, mixed, listed, members, instances.data]);

    return {
        data,
        error: instances.error ?? membership.error,
        refetch: () => Promise.all([instances.refetch(), ...(mixed ? [membership.refetch()] : [])]),
        members,
        incomplete: listed?.pages[0]?.incomplete ?? false,
    };
}
