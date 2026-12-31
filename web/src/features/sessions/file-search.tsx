import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {FormEvent, ReactElement} from "react";

import type {Schema} from "@/api/client";
import {searchFilesQuery, type FileSearchFilter} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {buttonClass} from "@/ui/button";
import {Field, Input, Select} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Empty, Pending} from "@/ui/notice";

import type {FilePlace} from "./file-dialogs";
import {joinPath, splitPath, writeSearch} from "./file-path";
import {SessionRefusal} from "./session-notice";

type FileMatch = Schema<"FileMatch">;

interface SearchProps {
    readonly place: FilePlace;
}

/** Searches names, content, and metadata on the agent, which bounds what it examines and returns. */
export function FileSearch({place}: SearchProps): ReactElement {
    const {instance, folder, volume} = place;
    const {id} = useWorkspace();
    const [name, setName] = useState("");
    const [content, setContent] = useState("");
    const [kind, setKind] = useState<"" | "file" | "folder">("");
    const [source, setSource] = useState<"" | "instance" | "configuration">("");
    const [active, setActive] = useState<FileSearchFilter>();
    const fallback: FileSearchFilter = {path: folder, volume};

    const query = useQuery({
        ...searchFilesQuery(id, instance.id, active ?? fallback),
        enabled: active !== undefined,
    });

    const ready: boolean = name.trim() !== "" || content.trim() !== "" || kind !== "" || source !== "";

    function submit(event: FormEvent<HTMLFormElement>): void {
        event.preventDefault();

        if (!ready) {
            return;
        }

        const trimmedName: string = name.trim();
        const trimmedContent: string = content.trim();

        setActive({
            ...fallback,
            ...(trimmedName === "" ? {} : {name: trimmedName}),
            ...(trimmedContent === "" ? {} : {content: trimmedContent}),
            ...(kind === "" ? {} : {kind}),
            ...(source === "" ? {} : {managed: source === "configuration"}),
        });
    }

    function clear(): void {
        setActive(undefined);
        setName("");
        setContent("");
        setKind("");
        setSource("");
    }

    const result = query.data;

    return (
        <section aria-label="Search files" className="mb-5 rounded-sm bg-sunk p-3">
            <form onSubmit={submit} className="grid gap-3">
                <div className="grid gap-3 sm:grid-cols-2">
                    <Field label="Name contains">
                        {links => (
                            <Input
                                {...links}
                                value={name}
                                maxLength={255}
                                onChange={event => setName(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Content contains">
                        {links => (
                            <Input
                                {...links}
                                value={content}
                                maxLength={1024}
                                onChange={event => setContent(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Kind">
                        {links => (
                            <Select
                                {...links}
                                value={kind}
                                onChange={event => setKind(event.target.value as "" | "file" | "folder")}
                            >
                                <option value="">Files and folders</option>
                                <option value="file">Files</option>
                                <option value="folder">Folders</option>
                            </Select>
                        )}
                    </Field>
                    <Field label="Source">
                        {links => (
                            <Select
                                {...links}
                                value={source}
                                onChange={event => setSource(
                                    event.target.value as "" | "instance" | "configuration",
                                )}
                            >
                                <option value="">Any source</option>
                                <option value="instance">Instance files</option>
                                <option value="configuration">Configuration</option>
                            </Select>
                        )}
                    </Field>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                    <button type="submit" disabled={!ready} className={buttonClass("primary")}>
                        Search
                    </button>
                    <button type="button" onClick={clear} className={buttonClass("quiet")}>Clear search</button>
                    <span className="text-note text-ink-mute">
                        Searches at most 5,000 entries and 32 MiB of content, returning up to 50 matches.
                    </span>
                </div>
            </form>
            {active === undefined && (
                <p className="mt-3 text-ink-soft">Name at least one filter to search this folder and its folders.</p>
            )}
            {active !== undefined && query.error !== null && (
                <SessionRefusal error={query.error} retry={query.refetch} />
            )}
            {active !== undefined && query.error === null && result === undefined && (
                <Pending rows={4} label="Searching files" />
            )}
            {active !== undefined && result !== undefined && (
                <div role="region" aria-label="Search results" className="mt-4">
                    <p role="status" className="text-ink-soft">
                        {result.matches.length} {result.matches.length === 1 ? "match" : "matches"} among{" "}
                        {result.scanned} scanned
                        {result.skipped > 0 && `, ${result.skipped} skipped`}.
                        {result.truncated && " The search stopped at its bound; narrow the filters to see more."}
                    </p>
                    {result.matches.length === 0
                        ? (
                            <Empty title="No files match these filters">
                                Try a shorter text, or choose another kind or source.
                            </Empty>
                        )
                        : (
                            <ul className="mt-2 grid gap-2">
                                {result.matches.map(match => (
                                    <SearchMatch key={match.path} place={place} match={match} />
                                ))}
                            </ul>
                        )}
                </div>
            )}
        </section>
    );
}

interface MatchProps {
    readonly place: FilePlace;
    readonly match: FileMatch;
}

function SearchMatch({place, match}: MatchProps): ReactElement {
    const {instance, folder, volume} = place;
    const {slug} = useWorkspace();
    const fullPath: string = joinPath(folder, match.path);
    const parts = splitPath(fullPath);
    const entry = match.entry;
    const files: boolean = entry.kind === "file" || entry.kind === "folder";

    const name: ReactElement = (
        <span className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="font-mono text-code break-all">{entry.name}{entry.kind === "folder" && "/"}</span>
            {entry.managed && <span className="text-note text-ink-mute">Configuration</span>}
            {entry.drifted && <span className="text-note text-warn">Edited on the machine</span>}
            {entry.rendered && <span className="text-note text-ink-mute">May contain secrets</span>}
            {!files && (
                <span className="text-note text-ink-mute">
                    {entry.kind === "link" ? "Link" : "Special file"}
                </span>
            )}
        </span>
    );

    return (
        <li className="rounded-sm bg-raised px-3 py-2 inset-ring inset-ring-rule">
            <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                {files
                    ? (
                        <Link
                            to="/$workspace/instances/$instanceId/$view"
                            params={{workspace: slug, instanceId: instance.id, view: "files"}}
                            search={previous => ({
                                env: previous.env,
                                ...(entry.kind === "folder"
                                    ? writeSearch({path: fullPath, volume})
                                    : writeSearch({path: parts.folder, volume}, parts.name)),
                            })}
                            className="decoration-edge underline-offset-3 hover:underline"
                        >
                            {name}
                        </Link>
                    )
                    : name}
                <span className="text-note text-ink-mute">
                    {entry.kind === "file" && `${formatBytes(entry.size)} · `}
                    <Moment at={entry.modifiedAt} />
                </span>
            </div>
            {match.lines !== undefined && match.lines.length > 0 && (
                <ul className="mt-1.5 grid gap-0.5 pl-1 font-mono text-code">
                    {match.lines.map(line => (
                        <li key={line.number} className="flex min-w-0 gap-2">
                            <span className="w-8 shrink-0 text-right text-ink-mute">{line.number}</span>
                            <span className="break-all">{line.text}</span>
                        </li>
                    ))}
                </ul>
            )}
        </li>
    );
}
