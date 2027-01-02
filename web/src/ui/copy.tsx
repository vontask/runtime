import {useEffect, useState} from "react";
import type {ReactElement} from "react";

import {Button} from "./button";

export async function writeClipboard(text: string): Promise<void> {
    if (window.isSecureContext) {
        await navigator.clipboard.writeText(text);

        return;
    }

    // The clipboard API is missing when Runtime is served over plain HTTP on a LAN.
    const area: HTMLTextAreaElement = document.createElement("textarea");

    area.value = text;

    document.body.append(area);

    area.select();

    document.execCommand("copy");

    area.remove();
}

interface CopyProps {
    readonly value: string;
    readonly label: string;
    readonly shown?: boolean;
}

export function Copy({value, label, shown = false}: CopyProps): ReactElement {
    const [copied, setCopied] = useState(false);

    useEffect(() => {
        if (!copied) {
            return;
        }

        const timer = setTimeout(() => setCopied(false), 1600);

        return () => clearTimeout(timer);
    }, [copied]);

    function write(): void {
        writeClipboard(value).then(() => setCopied(true), () => setCopied(false));
    }

    return (
        <>
            <span role="status" className="sr-only">{copied ? "Copied" : ""}</span>
            <Button
                small
                tone={shown ? "plain" : "quiet"}
                icon={copied ? "check" : "copy"}
                aria-label={copied ? "Copied" : label}
                onClick={write}
            >
                {shown ? (copied ? "Copied" : "Copy") : undefined}
            </Button>
        </>
    );
}

interface DigestProps {
    readonly value: string;
}

/** A digest cut to its first twelve characters, with the full value one press away. */
export function Digest({value}: DigestProps): ReactElement {
    const short: string = value.replace(/^sha256:/, "").slice(0, 12);

    return (
        <span className="inline-flex items-center gap-0.5 font-mono text-code">
            <span title={value}>{short}</span>
            <Copy value={value} label="Copy full digest" />
        </span>
    );
}

/** A value shown once, such as a token or an enrolment command. */
export function Snippet({value, label}: CopyProps): ReactElement {
    const command: boolean = value.includes("\n");

    return (
        <div
            className={`flex gap-2 rounded-sm bg-sunk p-2 pl-3 inset-ring inset-ring-rule ${command ? "items-start max-sm:flex-col-reverse" : "items-center"}`}
        >
            <code
                tabIndex={command ? 0 : undefined}
                className={`min-w-0 max-w-full flex-1 py-1 font-mono text-code ${command ? "overflow-x-auto whitespace-pre max-sm:w-full" : "break-all"}`}
            >
                {value}
            </code>
            <Copy shown value={value} label={label} />
        </div>
    );
}
