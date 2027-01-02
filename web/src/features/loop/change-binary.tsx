import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";

import {FactRow} from "./change-facts";
import type {LiveChange} from "./loop-text";

type Upload = Schema<"LoopUpload">;

interface ProgressText {
    readonly label: string;
    readonly tone: StatusTone;
    readonly detail: string;
}

const PROGRESS: Readonly<Record<Upload["state"], ProgressText>> = {
    wanted: {
        label: "Waiting for the machine",
        tone: "moving",
        detail: "The machine sends the file with one of its next reports. The change then continues by itself.",
    },
    checking: {
        label: "Being checked",
        tone: "moving",
        detail: "The server compares the file with its digest and looks for credentials in it.",
    },
    held: {
        label: "Holds credentials",
        tone: "warning",
        detail: "Somebody has to look at the credentials in the file and allow them in the asset.",
    },
    stored: {
        label: "Stored",
        tone: "settled",
        detail: "Configuration can refer to this version.",
    },
    failed: {
        label: "Failed",
        tone: "failed",
        detail: "Checking the change again requests another upload.",
    },
};

/** A binary shows no content. What matters is which file replaces which, and whether its bytes are in asset storage. */
export function BinaryChange({change}: {readonly change: LiveChange}): ReactElement {
    const {path, digest, size, successor, upload} = change;
    const current: string | undefined = successor?.digest ?? digest;
    const length: number | undefined = successor?.size ?? size;

    return (
        <Section
            title="What changed"
            note={successor === undefined
                ? "The file is a binary, so two versions of it are never merged. Publishing replaces the whole file."
                : "Another version was installed under a different name. Both files change together, and always "
                    + "through a change request."}
        >
            <dl className="border-t border-edge">
                {successor !== undefined && (
                    <>
                        <FactRow label="Removed"><FileName name={path} /></FactRow>
                        <FactRow label="Added"><FileName name={successor.path} /></FactRow>
                    </>
                )}
                <FactRow label="On the machine">
                    {length === undefined ? "Unknown size" : formatBytes(length)}
                    {current !== undefined && (
                        <span className="block font-mono text-note break-all text-ink-mute">{current}</span>
                    )}
                </FactRow>
                <FactRow label="Asset storage">
                    {upload === undefined
                        ? "The file has not been requested. It is uploaded once the change is to be published."
                        : <UploadProgress upload={upload} />}
                </FactRow>
            </dl>
        </Section>
    );
}

function FileName({name}: {readonly name: string}): ReactElement {
    return <span className="font-mono text-code font-semibold break-all">{name}</span>;
}

function UploadProgress({upload}: {readonly upload: Upload}): ReactElement {
    const {slug} = useWorkspace();
    const {state, version} = upload;
    const {label, tone, detail} = PROGRESS[state];

    return (
        <>
            <Status tone={tone}>{version === undefined ? label : `${label} as version ${version}`}</Status>
            <span className="block text-ink-soft">{detail}</span>
            {(state === "held" || state === "stored") && (
                <Link
                    to="/$workspace/assets"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    className="underline decoration-edge underline-offset-3"
                >
                    Open assets
                </Link>
            )}
        </>
    );
}
