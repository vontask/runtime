import {Fragment} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Glyph} from "@/ui/status";

const KINDS: Readonly<Record<Schema<"HookKind">, string>> = {
    command: "command",
    http: "HTTP request",
    console: "console line",
};

/** One line about a hook that has finished, or nothing while it runs. */
export function describeHook(hook: Schema<"HookPassage">): string | undefined {
    const {kind, state, code, milliseconds} = hook;

    if (state === "started") {
        return undefined;
    }

    const span: string = `${(milliseconds / 1000).toLocaleString("en-AU", {maximumFractionDigits: 1})} s`;
    const run: string = hook.try > 1 ? `, run ${hook.try}` : "";
    const reason: string = code === undefined ? "" : ` with ${code}`;

    return `${state === "succeeded" ? "Succeeded" : "Failed"} after ${span}${reason} (${KINDS[kind]}${run})`;
}

const CLOCK = new Intl.DateTimeFormat("en-AU", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
});

interface ListProps {
    readonly events: readonly Schema<"OperationEvent">[];
    /** Marks the newest event as still happening. */
    readonly live: boolean;
}

export function EventList({events, live}: ListProps): ReactElement {
    const divided: boolean = new Set(events.map(event => event.attempt)).size > 1;

    return (
        <ol aria-live={live ? "polite" : "off"}>
            {events.map((event, index) => {
                const {attempt, sequence, stage, message, at, hook} = event;
                const outcome: string | undefined = hook === undefined ? undefined : describeHook(hook);
                const previous = events[index - 1];

                return (
                    <Fragment key={`${attempt}/${sequence}`}>
                        {divided && previous?.attempt !== attempt && (
                            <li className="pt-2 pb-1 text-note font-medium text-ink-mute">Attempt {attempt}</li>
                        )}
                        <li className="flex items-baseline gap-x-4 py-0.5 max-sm:flex-wrap">
                            <time dateTime={at} className="font-mono text-code text-ink-mute">{CLOCK.format(new Date(at))}</time>
                            <span className="w-20 shrink-0 truncate font-mono text-code text-ink-soft" title={stage}>{stage}</span>
                            <span className="min-w-0 break-words max-sm:basis-full">
                                {outcome !== undefined && <span className="block font-medium">{outcome}</span>}
                                <span className={outcome === undefined ? "" : "whitespace-pre-wrap text-ink-soft"}>{message}</span>
                            </span>
                            {live && index === events.length - 1 && (
                                <span className="self-center"><Glyph tone="moving" /></span>
                            )}
                        </li>
                    </Fragment>
                );
            })}
        </ol>
    );
}
