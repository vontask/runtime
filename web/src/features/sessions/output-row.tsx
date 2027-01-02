import {memo} from "react";
import type {ReactElement} from "react";

import {formatExact} from "@/ui/moment";

import {markMatches, parseAnsi, type AnsiColour, type AnsiSegment} from "./ansi-text";
import type {ConsoleRow} from "./console-buffer";

const COLOURS: Readonly<Record<AnsiColour, string>> = {
    red: "text-ansi-red",
    green: "text-ansi-green",
    yellow: "text-ansi-yellow",
    blue: "text-ansi-blue",
    magenta: "text-ansi-magenta",
    cyan: "text-ansi-cyan",
    mute: "text-ink-mute",
    ink: "text-ink",
};

const WASHES: Readonly<Record<AnsiColour, string>> = {
    red: "bg-ansi-red/20 text-ink",
    green: "bg-ansi-green/20 text-ink",
    yellow: "bg-ansi-yellow/20 text-ink",
    blue: "bg-ansi-blue/20 text-ink",
    magenta: "bg-ansi-magenta/20 text-ink",
    cyan: "bg-ansi-cyan/20 text-ink",
    mute: "bg-hover text-ink",
    ink: "bg-ink text-on-ink",
};

function chooseColour({colour, wash, inverse = false, faint = false}: AnsiSegment): string {
    if (inverse) {
        return WASHES[colour ?? "ink"];
    }

    // An application chooses both colours for its own terminal. Only these pairs are legible in both themes.
    if (wash !== undefined) {
        return WASHES[wash];
    }

    return colour === undefined ? faint ? "text-ink-mute" : "" : COLOURS[colour];
}

function styleSegment(segment: AnsiSegment): string {
    const {bold = false, italic = false, underline = false, struck = false} = segment;

    return [
        chooseColour(segment),
        bold ? "font-semibold" : "",
        italic ? "italic" : "",
        underline ? "underline underline-offset-2" : "",
        struck ? "line-through" : "",
    ].filter(part => part !== "").join(" ");
}

interface TextProps {
    readonly text: string;
    readonly needle: string;
}

export function OutputText({text, needle}: TextProps): ReactElement {
    return (
        <>
            {markMatches(parseAnsi(text), needle).map(({matched = false, ...segment}, index) => matched
                ? (
                    <mark
                        key={index}
                        className="rounded-xs bg-here-wash text-ink underline decoration-here decoration-2 underline-offset-2"
                    >
                        {segment.text}
                    </mark>
                )
                : <span key={index} className={styleSegment(segment)}>{segment.text}</span>)}
        </>
    );
}

const COUNT = new Intl.NumberFormat("en-AU");

export function countLines(count: number): string {
    return count === 1 ? "1 line" : `${COUNT.format(count)} lines`;
}

const CLOCK = new Intl.DateTimeFormat("en-AU", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
});

interface RowProps {
    readonly row: ConsoleRow;
    /** The height assumed so far, which the observer compares with the real one. */
    readonly estimate: number;
    readonly timed: boolean;
    readonly focused: boolean;
    readonly needle: string;
    /** Watches the height of the row's element. */
    readonly observe: (element: HTMLElement | null) => (() => void) | undefined;
    readonly onPick?: ((position: number) => void) | undefined;
}

/** What stands where output is missing. It is part of the output, so it is read in the same order. */
function MissingRow({row}: {readonly row: ConsoleRow}): ReactElement {
    return (
        <p className="border-y border-dashed border-edge py-1 font-sans text-note text-ink-soft">
            {row.kind === "dropped"
                ? `${countLines(row.count)} missing here. They were counted but not recorded.`
                : "Output may be missing here. It was deleted to make room before it could be read."}
        </p>
    );
}

export const OutputRow = memo(function OutputRow(props: RowProps): ReactElement {
    const {row, estimate, timed, focused, needle, observe, onPick} = props;

    if (row.kind === "dropped" || row.kind === "lost") {
        return (
            <div ref={observe} data-key={row.key} data-estimate={estimate} className="px-3">
                <MissingRow row={row} />
            </div>
        );
    }

    if (row.kind === "command") {
        return (
            <div ref={observe} data-key={row.key} data-estimate={estimate} className="flex gap-2 px-3">
                <span aria-hidden="true" className="text-here select-none">&gt;</span>
                <span className="min-w-0 flex-1 font-semibold wrap-anywhere whitespace-break-spaces">
                    <span className="sr-only select-none">You sent: </span>
                    {row.text}
                </span>
            </div>
        );
    }

    const {at, position, stream, text} = row;
    const time: string = CLOCK.format(new Date(at));
    const faulty: boolean = stream === "stderr";

    // The isolation keeps characters that reverse the reading direction from affecting anything outside their line.
    return (
        <div
            ref={observe}
            data-key={row.key}
            data-estimate={estimate}
            className={`flex min-h-5 gap-3 border-l-2 pr-3 pl-2.5 ${faulty ? "border-edge" : "border-transparent"} ${focused ? "bg-here-wash" : ""}`}
        >
            {onPick === undefined
                ? timed && (
                    <time dateTime={at} title={formatExact(at)} className="shrink-0 text-ink-mute select-none">
                        {time}
                    </time>
                )
                : (
                    <button
                        type="button"
                        title={formatExact(at)}
                        onClick={() => onPick(position)}
                        className="min-h-6 shrink-0 self-start text-ink-mute underline decoration-edge underline-offset-3 select-none hover:text-ink"
                    >
                        <span className="sr-only">Show the output around </span>
                        {time}
                    </button>
                )}
            <span
                dir="ltr"
                title={faulty ? "Written to the error stream" : undefined}
                className="min-w-0 flex-1 self-center wrap-anywhere whitespace-break-spaces [tab-size:8] [unicode-bidi:isolate]"
            >
                {faulty && <span className="sr-only select-none">Error stream: </span>}
                <OutputText text={text} needle={needle} />
            </span>
        </div>
    );
});
