import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {liveChangesQuery, type LoopPlace} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Section} from "@/ui/page";

import {groupChanges, nameInstances, type ChangeGroup} from "./loop-actions";
import type {LiveChange, LiveState} from "./loop-text";
import {useConcerned} from "./loop-use";

interface OriginProps {
    /** Where the proposal or revision writes, because the API does not list changes by either. */
    readonly place: LoopPlace;
    /** Narrows the search where only one file is written. */
    readonly path?: string | undefined;
    readonly states: readonly LiveState[];
    readonly matches: (change: LiveChange) => boolean;
}

/** Leads from a proposal or revision back to the live changes that it came from. */
export function OriginSection({place, path, states, matches}: OriginProps): ReactElement | null {
    const {id, slug, findScope} = useWorkspace();
    const {scopeId = "", environmentId} = place;
    const enabled: boolean = useConcerned({node: findScope(scopeId), environmentId});
    const {data} = useInfiniteQuery({...liveChangesQuery(id, {...place, path, state: states}), enabled});

    const groups: readonly ChangeGroup[] = groupChanges(
        (data?.pages.flatMap(page => page.items) ?? []).filter(matches),
    );

    if (groups.length === 0) {
        return null;
    }

    return (
        <Section title="Where it came from" note="Loop took these changes from running instances.">
            <ul className="border-t border-edge">
                {groups.map(group => (
                    <li key={group.change.id} className="flex flex-wrap gap-x-4 border-b border-rule py-2">
                        <Link
                            to="/$workspace/loop/changes/$changeId"
                            params={{workspace: slug, changeId: group.change.id}}
                            search={previous => ({env: previous.env})}
                            className="font-mono text-code font-semibold break-all decoration-edge underline-offset-3 hover:underline"
                        >
                            {group.change.path}
                        </Link>
                        <span className="text-ink-soft">on {nameInstances(group)}</span>
                    </li>
                ))}
            </ul>
        </Section>
    );
}
