import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {includingGroupsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Icon} from "@/ui/icon";

/** The other groups of something, after the path that names its home. Absent when there are none. */
export function AlsoLine({node}: {readonly node: ScopeNode}): ReactElement | null {
    const {id, slug, findScope, findEnvironment} = useWorkspace();
    const {data} = useQuery({...includingGroupsQuery(id, node.scope.id), enabled: node.scope.kind !== "root"});
    const items = data?.items ?? [];

    if (items.length === 0) {
        return null;
    }

    return (
        <p className="flex flex-wrap items-center gap-x-1.5">
            <Icon name="link" size={14} />
            <span>Also in</span>
            {items.map(({group, matched, environmentIds = []}, index) => {
                const places: readonly string[] = environmentIds
                    .map(place => findEnvironment(place)?.name ?? "one environment");

                return (
                    <span key={group.id}>
                        {findScope(group.id) === undefined
                            ? group.name
                            : (
                                <Link
                                    to="/$workspace/scopes/$scopeId/$view"
                                    params={{workspace: slug, scopeId: group.id, view: "state"}}
                                    search={previous => ({env: previous.env})}
                                    className="rounded-xs text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                                >
                                    {group.name}
                                </Link>
                            )}
                        {places.length > 0 && ` (${places.join(", ")} only)`}
                        {matched && " (by its rule)"}
                        {index < items.length - 1 && ","}
                    </span>
                );
            })}
            {data?.incomplete === true && <span>and groups you cannot see</span>}
        </p>
    );
}
