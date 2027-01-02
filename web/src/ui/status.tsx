import type {ReactElement, ReactNode} from "react";

/**
 * The mark is coloured for every state that someone scans for. Words take a colour only when the state needs a person.
 */
export type StatusTone = "settled" | "moving" | "waiting" | "idle" | "unknown" | "warning" | "failed";

const COLOURS: Readonly<Record<StatusTone, string>> = {
    settled: "text-ink",
    moving: "text-ink",
    waiting: "text-ink-mute",
    idle: "text-ink-mute",
    unknown: "text-warn",
    warning: "text-warn",
    failed: "text-fail",
};

function drawGlyph(tone: StatusTone): ReactElement {
    switch (tone) {
        case "settled":
            return <circle cx="6" cy="6" r="4" fill="var(--gain-fill)" />;
        case "moving":
            return (
                <>
                    <circle cx="6" cy="6" r="4" fill="none" stroke="currentColor" strokeWidth="1.300" />
                    <path d="M6 2a4 4 0 0 1 0 8z" fill="currentColor" className="origin-center animate-turn" />
                </>
            );
        case "waiting":
            return (
                <circle
                    cx="6"
                    cy="6"
                    r="4"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.600"
                    strokeDasharray="1.600 2.590"
                />
            );
        case "idle":
            return <circle cx="6" cy="6" r="3.900" fill="none" stroke="currentColor" strokeWidth="1.400" />;
        case "unknown":
            return (
                <>
                    <rect
                        x="1.700"
                        y="1.700"
                        width="8.600"
                        height="8.600"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="1.300"
                    />
                    <path d="M4 6h4" stroke="currentColor" strokeWidth="1.500" />
                </>
            );
        case "warning":
            return <path d="M6 .8 11.600 11H.4z" fill="var(--warn-fill)" stroke="currentColor" strokeWidth=".9" />;
        case "failed":
            return (
                <>
                    <rect x="1" y="1" width="10" height="10" fill="var(--fail-fill)" />
                    <path d="M3.600 3.600l4.800 4.800M8.400 3.600 3.600 8.400" stroke="var(--sheet)" strokeWidth="1.500" />
                </>
            );
    }
}

export function Glyph({tone}: {readonly tone: StatusTone}): ReactElement {
    return (
        <svg aria-hidden="true" viewBox="0 0 12 12" width="12" height="12" className={`shrink-0 ${COLOURS[tone]}`}>
            {drawGlyph(tone)}
        </svg>
    );
}

interface StatusProps {
    readonly tone: StatusTone;
    /** Breaks a long state onto further lines where space is short, such as on phones. */
    readonly wrapping?: boolean;
    readonly children: ReactNode;
}

export function Status({tone, wrapping = false, children}: StatusProps): ReactElement {
    return (
        <span
            className={`inline-flex items-center gap-1.5 ${wrapping ? "" : "whitespace-nowrap"} ${COLOURS[tone]}`}
        >
            <Glyph tone={tone} />
            {children}
        </span>
    );
}
