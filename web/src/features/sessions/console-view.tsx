import {useEffect, useMemo, useRef, useState, useSyncExternalStore} from "react";
import type {FormEvent, KeyboardEvent, ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {usePreference} from "@/app/preference";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {writeClipboard} from "@/ui/copy";
import {Divider, Item, Menu} from "@/ui/menu";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";
import {SearchField} from "@/ui/toolbar";

import {stripAnsi} from "./ansi-text";
import {CommandField} from "./command-field";
import type {ConsoleRow} from "./console-buffer";
import {ConsoleOutput} from "./console-output";
import {SearchResults} from "./console-search";
import {createConsole, type ConsoleStore, type ConsoleView as View} from "./console-store";
import type {StreamState} from "./console-stream";
import {countLines} from "./output-row";
import {nameProvider, type SessionAccess, type SessionProvider} from "./session-access";
import {SessionNotice} from "./session-notice";
import {explainSession} from "./session-text";

interface StreamStatus {
    readonly tone: StatusTone;
    readonly label: string;
}

function describeStream(state: StreamState, following: boolean): StreamStatus {
    switch (state.kind) {
        case "connecting":
            return {tone: "moving", label: "Connecting"};
        case "live":
            return following ? {tone: "settled", label: "Live"} : {tone: "idle", label: "Paused"};
        case "waiting":
            return {tone: "unknown", label: "Reconnecting"};
        case "closed":
            return {tone: "idle", label: "Disconnected"};
    }
}

/** How long output is collected as the likely answer to a command before it is announced, in milliseconds. */
const ANSWER_DELAY = 1200;

const ANSWER_LINES = 5;

/** Reads out what follows a command. Announcing all output would never let a screen reader finish. */
function readAnswer(rows: readonly ConsoleRow[]): string {
    const start: number = rows.findLastIndex(row => row.kind === "command");
    const answers: readonly ConsoleRow[] = rows.slice(start + 1).filter(row => row.kind === "line");
    const rest: number = answers.length - ANSWER_LINES;

    const spoken: string = answers
        .slice(0, ANSWER_LINES)
        .map(row => "text" in row ? stripAnsi(row.text) : "")
        .join("\n");

    if (answers.length === 0) {
        return "Command sent. No output has followed yet.";
    }

    return rest > 0 ? `${spoken}\n${countLines(rest)} more` : spoken;
}

function useAnswer(store: ConsoleStore): readonly [string, () => void] {
    const [answer, setSpokenAnswer] = useState("");
    const timer = useRef<ReturnType<typeof setTimeout>>(undefined);

    useEffect(() => () => clearTimeout(timer.current), []);

    function awaitAnswer(): void {
        clearTimeout(timer.current);
        setSpokenAnswer("");

        timer.current = setTimeout(() => setSpokenAnswer(readAnswer(store.read().rows)), ANSWER_DELAY);
    }

    return [answer, awaitAnswer];
}

/** The loaded output as it was written, without colours. */
function writeText(rows: readonly ConsoleRow[]): string {
    return rows.flatMap(row => {
        switch (row.kind) {
            case "line":
                return [stripAnsi(row.text)];
            case "command":
                return [`> ${row.text}`];
            case "dropped":
                return [`[${countLines(row.count)} missing]`];
            case "lost":
                return ["[output may be missing here]"];
        }
    }).join("\n");
}

function saveText(name: string, text: string): void {
    const link: HTMLAnchorElement = document.createElement("a");
    const address: string = URL.createObjectURL(new Blob([text], {type: "text/plain;charset=utf-8"}));

    link.href = address;
    link.download = name;

    link.click();

    URL.revokeObjectURL(address);
}

interface ViewProps {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
    readonly provider: SessionProvider | undefined;
    readonly commands: readonly string[];
    readonly onCommand: (command: string) => void;
}

export function ConsoleView(props: ViewProps): ReactElement {
    const {instance, access, provider, commands, onCommand} = props;
    const {id} = useWorkspace();
    const [store] = useState(() => createConsole(id, instance.id));
    const view: View = useSyncExternalStore(store.watch, store.read);
    const [answer, awaitAnswer] = useAnswer(store);
    const [times, setTimesPreference] = usePreference("console.times");
    const [search, setSearchText] = useState("");
    const [needle, setNeedleText] = useState("");
    /** The newest row that the reader has cleared from view. */
    const [cleared, setClearedKey] = useState<number>();
    const panel = useRef<HTMLDivElement>(null);
    const announce = useToast();
    const timed: boolean = times === "shown";
    const {state, following, behind, unseen, earlier, loading, error, focus, edition} = view;

    const rows: readonly ConsoleRow[] = useMemo(
        () => cleared === undefined ? view.rows : view.rows.filter(row => row.key > cleared),
        [view.rows, cleared],
    );

    const status: StreamStatus = describeStream(state, following);
    const stopped: boolean = instance.observed.state === "stopped" || instance.observed.state === "failed";

    const readable: boolean = provider?.capabilities.has("output") !== false;

    useEffect(() => readable ? store.start() : undefined, [store, readable]);

    function focusOutput(): void {
        panel.current?.querySelector<HTMLElement>("[role=log]")?.focus();
    }

    function submitSearch(event: FormEvent): void {
        event.preventDefault();

        setNeedleText(search.trim());
    }

    function clearSearch(): void {
        setSearchText("");
        setNeedleText("");
    }

    function showContext(position: number): void {
        clearSearch();
        setClearedKey(undefined);

        store.visit(position);

        // The results are replaced by the output, which takes over the focus of the line that was chosen.
        requestAnimationFrame(focusOutput);
    }

    function showNewest(): void {
        store.follow(true);

        focusOutput();
    }

    /** The browser finds only the rows that are drawn, so its shortcut leads to the search of everything kept. */
    function catchFind(event: KeyboardEvent): void {
        if (event.key.toLowerCase() === "f" && (event.ctrlKey || event.metaKey) && !event.shiftKey && !event.altKey) {
            event.preventDefault();

            panel.current?.querySelector<HTMLElement>("input[type=search]")?.focus();
        }
    }

    function copyOutput(): void {
        writeClipboard(writeText(rows)).then(
            () => announce(`${countLines(rows.length)} copied`),
            () => announce("The browser refused to copy the output", true),
        );
    }

    const lead: ReactNode = cleared !== undefined ? (
        <Button small tone="quiet" onClick={() => setClearedKey(undefined)}>Show cleared output</Button>
    ) : earlier && (
        <span className="flex items-center gap-3">
            <Button small tone="quiet" busy={loading} onClick={() => void store.recall()}>Load earlier output</Button>
            {error !== undefined && (
                <span role="alert" className="truncate text-note text-fail">{explainSession(error).title}</span>
            )}
        </span>
    );

    const commandArea: ReactElement = (
        <CommandArea access={access} provider={provider} stopped={stopped}>
            <CommandField
                instanceId={instance.id}
                commands={commands}
                onSent={command => {
                    onCommand(command);

                    if (readable) {
                        clearSearch();

                        store.follow(true);
                        store.echo(command);

                        awaitAnswer();
                    }
                }}
            />
        </CommandArea>
    );

    if (!readable) {
        return (
            <div className="max-w-3xl">
                <SessionNotice title="The output is not available here">
                    {nameProvider(provider?.name ?? "")} does not pass an application's output to Runtime. Commands
                    still reach it, and its own panel shows what it answers.
                </SessionNotice>
                {commandArea}
            </div>
        );
    }

    return (
        <div
            ref={panel}
            onKeyDown={catchFind}
            className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-sm inset-ring inset-ring-line max-sm:-mx-4 max-sm:rounded-none"
        >
            <div className="flex items-center gap-1 border-b border-rule bg-ground py-1 pr-1.5 pl-3">
                <span role="status" className="mr-auto pr-2">
                    <Status tone={status.tone}>{status.label}</Status>
                </span>
                <form role="search" onSubmit={submitSearch} className="flex min-w-0 flex-1 justify-end">
                    <SearchField
                        label="Search the output"
                        placeholder="Search the output"
                        className="w-72"
                        value={search}
                        onChange={text => {
                            setSearchText(text.slice(0, 200));

                            if (text === "") {
                                setNeedleText("");
                            }
                        }}
                    />
                    <button type="submit" className="sr-only" tabIndex={-1}>Search</button>
                </form>
                <Button
                    small
                    tone="quiet"
                    aria-pressed={timed}
                    onClick={() => setTimesPreference(timed ? undefined : "shown")}
                    className="aria-pressed:bg-hover aria-pressed:text-ink"
                >
                    Timestamps
                </Button>
                <Menu trigger={<Button small tone="quiet" icon="more" aria-label="Output actions" />}>
                    <Item icon="copy" disabled={rows.length === 0} onSelect={copyOutput}>Copy loaded output</Item>
                    <Item
                        icon="download"
                        disabled={rows.length === 0}
                        onSelect={() => saveText(`${instance.name}-console.txt`, writeText(rows))}
                    >
                        Save loaded output
                    </Item>
                    <Divider />
                    <Item
                        icon="remove"
                        note="Only for you. Nothing is deleted"
                        disabled={rows.length === 0}
                        onSelect={() => {
                            setClearedKey(rows.at(-1)?.key);

                            store.follow(true);
                        }}
                    >
                        Clear the view
                    </Item>
                </Menu>
            </div>
            <ConsoleNotices state={state} stopped={stopped} empty={rows.length === 0} reconnect={store.reconnect} />
            {needle !== "" && (
                <SearchResults
                    key={needle}
                    instanceId={instance.id}
                    needle={needle}
                    onPick={showContext}
                    onClose={clearSearch}
                />
            )}
            <div className={`relative min-h-40 flex-1 flex-col ${needle === "" ? "flex" : "hidden"}`}>
                <ConsoleOutput
                    key={edition}
                    label={`Output of ${instance.name}`}
                    rows={rows}
                    following={following}
                    timed={timed}
                    focus={focus}
                    lead={lead === false ? undefined : lead}
                    empty={cleared !== undefined
                        ? "New output appears here."
                        : state.kind === "live"
                            ? "The application has not written anything yet. Its output appears here as it arrives."
                            : state.kind === "connecting" ? "" : "No output has been loaded yet."}
                    onFollow={store.follow}
                />
                {!following && (
                    <div className="pointer-events-none absolute inset-x-0 bottom-3 flex justify-center px-3">
                        <Button
                            icon="down"
                            onClick={showNewest}
                            className="pointer-events-auto shadow-float"
                        >
                            {unseen > 0 && !behind ? `${countLines(unseen)} below` : "Newest output"}
                        </Button>
                    </div>
                )}
            </div>
            <span role="status" className="sr-only whitespace-pre-line">{answer}</span>
            {commandArea}
        </div>
    );
}

interface NoticesProps {
    readonly state: StreamState;
    readonly stopped: boolean;
    readonly empty: boolean;
    readonly reconnect: () => void;
}

function ConsoleNotices({state, stopped, empty, reconnect}: NoticesProps): ReactElement | null {
    if (state.kind === "closed") {
        const {title, detail} = explainSession(state.error);

        return (
            <div role="alert" className="border-b border-rule p-2">
                <SessionNotice
                    tone="warning"
                    title={title}
                    action={<Button small icon="restart" onClick={reconnect}>Try again</Button>}
                >
                    {detail}
                </SessionNotice>
            </div>
        );
    }

    if (state.kind === "waiting") {
        const {title, detail} = explainSession(state.error);

        return (
            <div className="border-b border-rule p-2">
                <SessionNotice tone="warning" title={title}>
                    {state.error.code === "session_lost" ? "" : `${detail} `}
                    The console reconnects by itself and continues where it stopped, because the machine keeps
                    recording.
                </SessionNotice>
            </div>
        );
    }

    if (!stopped) {
        return null;
    }

    return (
        <div className="border-b border-rule p-2">
            <SessionNotice title="The application is not running">
                {empty
                    ? "Output appears here once it starts."
                    : "This is what it wrote before it stopped. New output appears here once it starts again."}
            </SessionNotice>
        </div>
    );
}

interface AreaProps {
    readonly access: SessionAccess;
    readonly provider: SessionProvider | undefined;
    readonly stopped: boolean;
    readonly children: ReactNode;
}

/** Shows the command field, or says why there is none. */
function CommandArea({access, provider, stopped, children}: AreaProps): ReactElement {
    if (!access.command) {
        return (
            <p className="border-t border-rule px-3 py-2 text-note text-ink-mute">
                You can read this console. Your role does not allow you to send commands to it. A
                workspace administrator can give you access.
            </p>
        );
    }

    if (provider?.capabilities.has("console") === false) {
        return (
            <p className="border-t border-rule px-3 py-2 text-note text-ink-mute">
                {nameProvider(provider.name)} does not accept console commands.
            </p>
        );
    }

    if (stopped) {
        return <p className="border-t border-rule px-3 py-2 text-note text-ink-mute">You can send commands once the application is running.</p>;
    }

    return <>{children}</>;
}
