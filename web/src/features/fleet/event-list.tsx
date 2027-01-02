import {Fragment} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {CodeNote} from "@/ui/notice";
import {Glyph} from "@/ui/status";

const KINDS: Readonly<Record<Schema<"HookKind">, string>> = {
    command: "command",
    http: "HTTP request",
    console: "console line",
};

/** Why a hook or a procedure failed. The line leaves other codes to the note below it. */
const REASONS: Readonly<Record<string, string>> = {
    hook_failed: "because it reported an error",
    hook_timed_out: "because it took too long",
    hook_refused: "because the machine does not allow it",
    hook_interrupted: "because it may already have run and must not run twice",
    install_failed: "because it reported an error",
    upgrade_failed: "because it reported an error",
    procedure_timed_out: "because it took too long",
};

function explainFailure(code: string | undefined): string {
    const reason: string | undefined = REASONS[code ?? ""];

    return reason === undefined ? "" : ` ${reason}`;
}

/** One line about a hook that has finished, or nothing while it runs. */
export function describeHook(hook: Schema<"HookPassage">): string | undefined {
    const {kind, state, code, milliseconds} = hook;

    if (state === "started") {
        return undefined;
    }

    const span: string = `${(milliseconds / 1000).toLocaleString("en-AU", {maximumFractionDigits: 1})} s`;
    const run: string = hook.try > 1 ? `, run ${hook.try}` : "";
    const named: string = hook.rule === undefined ? "" : `hook ${hook.rule}, `;
    const verb: string = state === "succeeded" ? "Succeeded" : "Failed";

    return `${verb} after ${span}${explainFailure(code)} (${named}${KINDS[kind]}${run})`;
}

/** One line about a procedure event, naming the procedure and its phase. */
export function describeProcedure({name, phase, code}: Schema<"ProcedurePassage">): string {
    const state: string = phase === "succeeded" ? "completed" : phase;

    return `${name} procedure ${state}${explainFailure(code)}`;
}

const PROCEDURES: ReadonlySet<string> = new Set(["install", "upgrade"]);

/** What the agent itself says about a procedure, for events stored before procedure markers existed. */
const REPORTS = /^(Running the|The) (installation|upgrade procedure) [^\n]*\.$/;

/** Whether an event holds what a procedure printed, which has to keep its lines and columns. */
export function holdsOutput(
    {stage, message, procedure}: Pick<Schema<"OperationEvent">, "stage" | "message" | "procedure">,
): boolean {
    if (procedure !== undefined) {
        return procedure.phase === "output";
    }

    return PROCEDURES.has(stage) && !REPORTS.test(message);
}

/** What each stage that an agent reports is for. A newer agent may know others, which appear under their own name. */
const STAGES: Readonly<Record<string, string>> = {
    prepare: "Prepare",
    stage: "Download",
    provision: "Create instance",
    takeover: "Take over data",
    import: "Import data",
    snapshot: "Back up",
    drift: "Live changes",
    settings: "Settings",
    hook: "Hook",
    hooks: "Hooks",
    change: "Change hook",
    drain: "Drain players",
    stop: "Stop",
    promote: "Put in place",
    install: "Install",
    upgrade: "Upgrade",
    start: "Start",
    ready: "Health check",
    restore: "Restore data",
    rollback: "Roll back",
    remove: "Remove",
    erase: "Delete data",
    failed: "Failed",
};

function nameStage(stage: string): string {
    const words: string = stage.replaceAll("_", " ");

    return STAGES[stage] ?? `${words.charAt(0).toUpperCase()}${words.slice(1)}`;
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
                const {attempt, sequence, stage, message, at, hook, procedure} = event;
                const outcome: string | undefined = hook === undefined ? undefined : describeHook(hook);
                const reported: string | undefined = procedure === undefined ? undefined : describeProcedure(procedure);
                const previous = events[index - 1];
                const code: string | undefined = hook?.code ?? procedure?.code;
                const output: boolean = holdsOutput(event);

                return (
                    <Fragment key={`${attempt}/${sequence}`}>
                        {divided && previous?.attempt !== attempt && (
                            <li className="pt-2 pb-1 text-note font-medium text-ink-mute">Attempt {attempt}</li>
                        )}
                        <li className="flex items-baseline gap-x-4 py-0.5 max-sm:flex-wrap">
                            <time dateTime={at} className="shrink-0 text-ink-mute tabular-nums">{CLOCK.format(new Date(at))}</time>
                            <span className="w-28 shrink-0 truncate text-ink-soft">{nameStage(stage)}</span>
                            <span className="min-w-0 break-words max-sm:basis-full">
                                {outcome !== undefined && <span className="block font-medium">{outcome}</span>}
                                {reported !== undefined && <span className="block font-medium">{reported}</span>}
                                {output
                                    ? <code className="block font-mono text-code whitespace-pre-wrap">{message}</code>
                                    : (
                                        <span className={outcome === undefined && reported === undefined
                                            ? ""
                                            : "whitespace-pre-wrap text-ink-soft"}>
                                            {message}
                                        </span>
                                    )}
                                {code !== undefined && (
                                    <span className="text-ink-mute"><CodeNote code={code} /></span>
                                )}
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
