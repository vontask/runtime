import {useMutation} from "@tanstack/react-query";
import {useId, useRef, useState} from "react";
import type {ClipboardEvent, FormEvent, KeyboardEvent, ReactElement} from "react";

import {api, isCode, settle} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Heading, Item, Menu} from "@/ui/menu";

import {explainSession} from "./session-text";

const BYTE_LIMIT = 4096;

const RECALL_LIMIT = 100;

/** How many earlier commands the menu lists. The arrow keys reach all of them. */
const MENU_LIMIT = 12;

/** Adds a command to those that can be recalled. Sending one twice in a row keeps it once. */
export function rememberCommand(commands: readonly string[], command: string): readonly string[] {
    return commands.at(-1) === command ? commands : [...commands, command].slice(-RECALL_LIMIT);
}

function describeFailure(error: Error): string {
    // A repeated command can do harm, so nobody should have to guess whether it was received.
    if (isCode(error, "session_lost", "session_failed", "unreachable")) {
        return "The connection failed before an answer arrived. The application may have received the command, so "
            + "check the output before you send it again.";
    }

    const {title, detail} = explainSession(error);

    return `${title}. ${detail}`;
}

interface FieldProps {
    readonly instanceId: string;
    /** Commands sent since the page was opened, oldest first. They may hold secrets, so they are never stored. */
    readonly commands: readonly string[];
    readonly onSent: (command: string) => void;
}

export function CommandField({instanceId, commands, onSent}: FieldProps): ReactElement {
    const {id} = useWorkspace();
    const [text, setCommandText] = useState("");
    const [refusal, setRefusalText] = useState<string>();
    /** How many commands back the reader has gone, and what they had typed before. */
    const [recalled, setRecalledStep] = useState({steps: 0, draft: ""});
    const note: string = useId();
    const field = useRef<HTMLInputElement>(null);

    const mutation = useMutation({
        mutationFn: (command: string) => settle(api.POST(
            "/workspaces/{workspaceId}/instances/{instanceId}/console/commands",
            {params: {path: {workspaceId: id, instanceId}}, body: {command}},
        )),
        onSuccess: (_, command) => {
            // Something typed while the command was on its way is the next one.
            setCommandText(current => current === command ? "" : current);
            setRecalledStep({steps: 0, draft: ""});
            onSent(command);
        },
        // The mutation keeps what it was called with, which must not outlive its purpose.
        gcTime: 0,
    });

    function change(next: string): void {
        setCommandText(next);
        setRefusalText(undefined);
        setRecalledStep({steps: 0, draft: ""});
    }

    function submit(event: FormEvent): void {
        event.preventDefault();

        if (text === "" || mutation.isPending) {
            return;
        }

        if (new TextEncoder().encode(text).length > BYTE_LIMIT) {
            setRefusalText("A command can hold at most 4,096 bytes. Shorten it and send it again.");

            return;
        }

        setRefusalText(undefined);

        mutation.mutate(text);
    }

    function recall(event: KeyboardEvent<HTMLInputElement>): void {
        const step: number = event.key === "ArrowUp" ? 1 : event.key === "ArrowDown" ? -1 : 0;
        const steps: number = recalled.steps + step;

        if (step === 0 || steps < 0 || steps > commands.length || event.nativeEvent.isComposing) {
            return;
        }

        const draft: string = recalled.steps === 0 ? text : recalled.draft;

        event.preventDefault();

        setRecalledStep({steps, draft});
        setCommandText(steps === 0 ? draft : commands.at(-steps) ?? "");
    }

    /** A text field would silently join pasted lines into one command that nobody wrote. */
    function inspectPaste(event: ClipboardEvent): void {
        if (/[\r\n]/.test(event.clipboardData.getData("text").trim())) {
            event.preventDefault();

            setRefusalText("The console accepts one line at a time. Paste each command on its own.");
        }
    }

    const problem: string | undefined = refusal
        ?? (mutation.error === null ? undefined : describeFailure(mutation.error));

    return (
        <form onSubmit={submit} className="border-t border-line bg-sunk">
            <div className="flex items-center gap-1 pr-1.5 focus-within:inset-ring-2 focus-within:inset-ring-here">
                <div className="flex h-10 min-w-0 flex-1 items-center font-mono text-code pointer-coarse:h-12 pointer-coarse:text-lead">
                    <span aria-hidden="true" className="pl-3 text-ink-mute select-none">&gt;</span>
                    <input
                        ref={field}
                        type="text"
                        aria-label="Command"
                        aria-describedby={note}
                        aria-invalid={problem === undefined ? undefined : true}
                        placeholder="Send a command"
                        autoComplete="off"
                        autoCapitalize="off"
                        autoCorrect="off"
                        spellCheck={false}
                        enterKeyHint="send"
                        value={text}
                        onChange={event => change(event.target.value)}
                        onKeyDown={recall}
                        onPaste={inspectPaste}
                        className="h-full min-w-0 flex-1 bg-transparent px-2 text-ink outline-none placeholder:text-ink-mute"
                    />
                </div>
                {commands.length > 0 && (
                    <Menu
                        trigger={<Button small tone="quiet" icon="up" aria-label="Earlier commands" />}
                    >
                        <Heading>Sent since you opened this page</Heading>
                        {[...new Set(commands.toReversed())].slice(0, MENU_LIMIT).map(command => (
                            <Item
                                key={command}
                                onSelect={() => {
                                    change(command);

                                    // The menu returns the focus to its button when it closes, which comes later.
                                    setTimeout(() => field.current?.focus());
                                }}
                            >
                                <span className="font-mono text-code break-all">{command}</span>
                            </Item>
                        ))}
                    </Menu>
                )}
                <Button small type="submit" busy={mutation.isPending} disabled={text === ""}>Send</Button>
            </div>
            <p
                id={note}
                role="status"
                className={problem === undefined ? "sr-only" : "max-w-3xl px-3 pb-2 text-note text-fail"}
            >
                {problem ?? (commands.length > 0 ? "Press the up arrow to recall earlier commands." : "")}
            </p>
        </form>
    );
}
