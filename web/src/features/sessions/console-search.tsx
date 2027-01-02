import {useInfiniteQuery} from "@tanstack/react-query";
import {useMemo} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Pending} from "@/ui/notice";

import {createRows, type ConsoleRow} from "./console-buffer";
import {ConsoleOutput} from "./console-output";
import {countLines} from "./output-row";
import {SessionRefusal} from "./session-notice";

const MATCH_LIMIT = 200;

interface ResultProps {
    readonly instanceId: string;
    readonly needle: string;
    readonly onPick: (position: number) => void;
    readonly onClose: () => void;
}

/** Searches everything the machine has kept. Each request is recorded, so it runs only when the reader asks. */
export function SearchResults({instanceId, needle, onPick, onClose}: ResultProps): ReactElement {
    const {id} = useWorkspace();

    const query = useInfiniteQuery({
        queryKey: ["live", id, instanceId, "search", needle],
        queryFn: ({signal, pageParam}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/instances/{instanceId}/console/history",
            {
                signal,
                params: {
                    path: {workspaceId: id, instanceId},
                    query: {
                        search: needle,
                        limit: MATCH_LIMIT,
                        ...(pageParam === undefined ? {} : {before: pageParam}),
                    },
                },
            },
        )),
        initialPageParam: undefined as number | undefined,
        getNextPageParam: ({earlier, lines}) => earlier ? lines[0]?.position : undefined,
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
        retry: false,
        gcTime: 0,
    });

    const rows: readonly ConsoleRow[] = useMemo(
        () => (query.data?.pages ?? []).toReversed().flatMap(createRows),
        [query.data],
    );

    const count: string = `${countLines(rows.length)}${query.hasNextPage ? " or more" : ""}`;

    return (
        <section aria-label="Search results" className="flex min-h-40 flex-1 flex-col">
            <div className="flex flex-wrap border-b border-rule px-3 py-1.5 items-center justify-between gap-2">
                <p role="status" className="min-w-0 break-words text-ink-soft">
                    {query.data !== undefined && (rows.length === 0
                        ? `Nothing that the machine has kept contains “${needle}”.`
                        : `${count} with “${needle}”. Choose a time to see what happened around it.`)}
                </p>
                <Button small onClick={onClose}>Back to the output</Button>
            </div>
            {query.isPending && <div className="px-3"><Pending label="Searching the output" /></div>}
            {query.error !== null && (
                <div className="px-3"><SessionRefusal error={query.error} retry={query.refetch} /></div>
            )}
            {rows.length > 0 && (
                <ConsoleOutput
                    timed
                    label={`Lines with ${needle}`}
                    rows={rows}
                    following={false}
                    needle={needle}
                    empty=""
                    lead={query.hasNextPage
                        ? (
                            <Button
                                small
                                tone="quiet"
                                busy={query.isFetchingNextPage}
                                onClick={() => void query.fetchNextPage()}
                            >
                                Load earlier matches
                            </Button>
                        )
                        : undefined}
                    onPick={onPick}
                />
            )}
        </section>
    );
}
