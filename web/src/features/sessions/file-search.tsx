import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {FormEvent, ReactElement} from "react";

import type {Schema} from "@/api/client";
import {fileSearchQuery, searchFilesQuery, type FileSearchFilter} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {pickIcon} from "@/features/files/file-icon";
import {Button, buttonClass} from "@/ui/button";
import {Field, Input, Select} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Pending} from "@/ui/notice";

import type {FilePlace} from "./file-dialogs";
import {joinPath, splitPath, writeSearch} from "./file-path";
import {FileSearchOptions} from "./file-search-options";
import {
    describeBounds,
    describeLimited,
    describeProgress,
    describeSkips,
    PLAIN_SEARCH,
    readSearch,
    writeSearchOptions,
    type SearchDraft,
} from "./file-search-text";
import {SessionRefusal} from "./session-notice";

type FileMatch = Schema<"FileMatch">;

interface SearchProps {
    readonly place: FilePlace;
    readonly onClose: () => void;
}

/** Searches names, content, and metadata on the agent, which bounds what it examines and returns. */
export function FileSearch({place, onClose}: SearchProps): ReactElement {
    const {instance, folder, volume} = place;
    const {id} = useWorkspace();
    const [name, setName] = useState("");
    const [content, setContent] = useState("");
    const [kind, setKind] = useState<"" | "file" | "folder">("");
    const [source, setSource] = useState<"" | "instance" | "configuration">("");
    const [active, setActive] = useState<FileSearchFilter>();
    const [edited, setEdited] = useState<SearchDraft>();
    const fallback: FileSearchFilter = {path: folder, volume};

    const query = useQuery({
        ...searchFilesQuery(id, instance.id, active ?? fallback),
        enabled: active !== undefined,
    });

    const {data: preferences, isPending: waiting} = useQuery(fileSearchQuery);

    // Until somebody changes them here, the options are those that the person saved.
    const draft: SearchDraft = edited ?? (preferences === undefined ? PLAIN_SEARCH : readSearch(preferences.options));
    const {options, problems} = writeSearchOptions(draft, preferences?.maxima);

    const filtered: boolean = name.trim() !== "" || content.trim() !== "" || kind !== "" || source !== "";
    const ready: boolean = filtered && !waiting && Object.keys(problems).length === 0;

    function submit(event: FormEvent<HTMLFormElement>): void {
        event.preventDefault();

        if (!ready) {
            return;
        }

        // Spaces at the ends of a pattern have a meaning.
        const trimmedName: string = draft.nameRegex ? name : name.trim();
        const trimmedContent: string = draft.contentRegex ? content : content.trim();

        setActive({
            ...fallback,
            ...(trimmedName === "" ? {} : {name: trimmedName}),
            ...(trimmedContent === "" ? {} : {content: trimmedContent}),
            ...(kind === "" ? {} : {kind}),
            ...(source === "" ? {} : {managed: source === "configuration"}),
            options,
        });
    }

    function clear(): void {
        setActive(undefined);
        setName("");
        setContent("");
        setKind("");
        setSource("");
        setEdited(undefined);
    }

    const result = query.data;

    return (
        <section aria-label="Search files" className="mb-4 rounded-sm bg-sunk p-3">
            <div className="mb-2 flex items-center justify-between gap-3">
                <p className="font-medium">
                    Search in {folder === "" ? volume ?? "all files" : folder}
                </p>
                <Button small tone="quiet" icon="close" aria-label="Close the search" onClick={onClose} />
            </div>
            <form onSubmit={submit} className="grid gap-3">
                <div className="grid gap-3 sm:grid-cols-2">
                    <Field label={draft.nameRegex ? "Name matches" : "Name contains"}>
                        {links => (
                            <Input
                                {...links}
                                value={name}
                                maxLength={1000}
                                onChange={event => setName(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label={draft.contentRegex ? "Content matches" : "Content contains"}>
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
                {preferences !== undefined && (
                    <FileSearchOptions draft={draft} preferences={preferences} onChange={setEdited} />
                )}
                <div className="flex flex-wrap items-center gap-2">
                    <button type="submit" disabled={!ready} className={buttonClass("primary")}>
                        Search
                    </button>
                    <button type="button" onClick={clear} className={buttonClass("quiet")}>Clear search</button>
                    {preferences !== undefined && (
                        <span className="text-note text-ink-mute">{describeBounds(options, preferences)}</span>
                    )}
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
                    <div role="status" className="grid gap-2 text-ink-soft">
                        <p>{[describeProgress(result), describeSkips(result)].filter(Boolean).join(" ")}</p>
                        {result.truncated && (
                            <Callout tone="warning">
                                <p className="font-medium">This search is incomplete</p>
                                {describeLimited(result).map(reason => <p key={reason}>{reason}</p>)}
                                <p>Narrow the filters, or raise a limit in the advanced search options.</p>
                            </Callout>
                        )}
                    </div>
                    {result.matches.length === 0
                        ? (
                            <Empty title={result.truncated ? "No matches so far" : "No files match these filters"}>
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
            <Icon name={pickIcon(entry.name, entry.kind)} className="text-ink-mute" />
            <span className="break-all">{match.path}</span>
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
            {match.moreLines && <p className="mt-1.5 text-note text-ink-mute">Further lines match.</p>}
        </li>
    );
}
