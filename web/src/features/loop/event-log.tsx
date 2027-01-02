import {useInfiniteQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {loopEventsQuery, type EventFilter} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

import {describeEvent} from "./loop-text";

interface LogProps {
    readonly filter: EventFilter;
    readonly label: string;
}

/** What happened to a change, or to Loop in one application and environment. */
export function EventLog({filter, label}: LogProps): ReactElement {
    const {id} = useWorkspace();
    const query = useInfiniteQuery(loopEventsQuery(id, filter));
    const events: readonly Schema<"LoopEvent">[] = query.data?.pages.flatMap(page => page.items) ?? [];

    return (
        <>
            {query.error !== null && <Failure error={query.error} subject="the history" retry={query.refetch} />}
            {query.isPending && <Pending rows={3} />}
            {query.isSuccess && events.length === 0 && <p className="py-2 text-ink-mute">Nothing has happened yet.</p>}
            {events.length > 0 && (
                <Ledger label={label} columns={["What happened", "Why", "Who", "When"]}>
                    {events.map(event => {
                        const {label: title, tone, detail} = describeEvent(event);

                        return (
                            <tr key={event.id}>
                                <Cell><Status tone={tone}>{title}</Status></Cell>
                                <Cell label="Why"><span className="block max-w-xl text-ink-soft">{detail}</span></Cell>
                                <Cell label="Who">{event.actor.kind === "system" ? "Runtime" : event.actor.name}</Cell>
                                <Cell label="When"><Moment at={event.at} /></Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            <More query={query} />
        </>
    );
}
