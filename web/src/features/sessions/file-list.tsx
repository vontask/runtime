import {Link} from "@tanstack/react-router";
import {useMemo, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {formatBytes} from "@/features/configuration/layers";
import {pickIcon} from "@/features/files/file-icon";
import {compareNodes} from "@/features/files/file-nodes";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Icon} from "@/ui/icon";
import {Moment} from "@/ui/moment";
import {Empty} from "@/ui/notice";
import {SelectionBar} from "@/ui/toolbar";

import type {FileAction} from "./file-actions";
import {SELECTION_LIMIT, type FilePlace} from "./file-dialogs";
import {containsPath, formatMode, joinPath} from "./file-path";
import type {Entry} from "./live-tree";

/** Drawing thousands of rows at once makes the page slow, so a large folder is shown in parts. */
const CHUNK_SIZE = 200;

export function sortEntries(entries: readonly Entry[]): readonly Entry[] {
    return entries.toSorted((left, right) => compareNodes(
        {...left, path: left.name, value: left},
        {...right, path: right.name, value: right},
    ));
}

interface ListProps {
    readonly place: FilePlace;
    readonly entries: readonly Entry[];
    readonly truncated: boolean;
    readonly filter: string;
    /** Whether the file at a path has text that was not saved. */
    readonly unsaved: (path: string) => boolean;
    readonly menu: (entry: Entry) => ReactNode;
    readonly onAct: (action: FileAction, entries: readonly Entry[]) => void;
}

/** One live folder with where each entry comes from, and what can be done to several of them. */
export function FileList(props: ListProps): ReactElement {
    const {place, entries, truncated, filter, unsaved, menu, onAct} = props;
    const {instance: {observed: {drifted}}, access, folder, volume} = place;
    const [limit, setRowLimit] = useState(CHUNK_SIZE);
    const [marked, setMarkedNames] = useState<ReadonlySet<string>>(new Set());
    const needle: string = filter.trim().toLowerCase();

    const matches: readonly Entry[] = useMemo(
        () => sortEntries(entries).filter(({name}) => name.toLowerCase().includes(needle)),
        [entries, needle],
    );

    // An entry that a filter hides or that has disappeared does not count, so nothing out of sight is ever changed.
    const chosen: readonly Entry[] = matches.filter(({name}) => marked.has(name));
    const excessive: boolean = chosen.length > SELECTION_LIMIT;

    const columns: readonly Column<Entry>[] = useMemo(() => [
        {
            key: "name",
            label: "Name",
            // Folders stay together at one end, in either direction.
            sort: ({name, kind}) => `${kind === "folder" ? 0 : 1} ${name}`,
            render: entry => <EntryName folder={folder} entry={entry} />,
        },
        ...(volume !== undefined ? [] : [{
            key: "source",
            label: "Source",
            sort: entry => nameSource(entry),
            render: entry => {
                const path: string = joinPath(folder, entry.name);

                return (
                    <EntrySource
                        entry={entry}
                        unsaved={unsaved(path)}
                        edited={entry.kind === "folder" && containsPath(path, drifted)}
                    />
                );
            },
        } satisfies Column<Entry>]),
        {
            key: "size",
            label: "Size",
            numeric: true,
            sort: ({kind, size}) => kind === "file" ? size : undefined,
            render: ({kind, size}) => kind === "file" && (
                <span className="whitespace-nowrap text-ink-soft">{formatBytes(size)}</span>
            ),
        },
        {
            key: "modified",
            label: "Modified",
            sort: ({modifiedAt}) => Date.parse(modifiedAt),
            render: ({modifiedAt}) => <span className="text-ink-soft"><Moment at={modifiedAt} /></span>,
        },
        {
            key: "mode",
            label: "Mode",
            above: "xl",
            sort: ({mode}) => mode,
            render: ({mode}) => <span className="text-ink-soft">{formatMode(mode)}</span>,
        },
    ], [folder, volume, unsaved, drifted]);

    if (entries.length === 0) {
        return (
            <Empty title="This folder is empty">
                {access.write && "Upload a file or create one, and it appears here."}
            </Empty>
        );
    }

    if (matches.length === 0) {
        return <p className="py-3 text-ink-mute">No name contains “{filter.trim()}”.</p>;
    }

    return (
        <>
            {access.write && (
                <SelectionBar
                    count={chosen.length}
                    noun="entry"
                    plural="entries"
                    onClear={() => setMarkedNames(new Set())}
                >
                    <Button small icon="archive" disabled={excessive} onClick={() => onAct("compress", chosen)}>
                        Compress
                    </Button>
                    <Button small tone="danger" disabled={excessive} onClick={() => onAct("delete", chosen)}>
                        Delete
                    </Button>
                    {excessive && (
                        <span className="text-note text-warn">At most {SELECTION_LIMIT} can be changed at once</span>
                    )}
                </SelectionBar>
            )}
            <DataTable
                label="Files"
                rows={matches}
                columns={columns}
                identify={({name}) => name}
                describe={({name}) => name}
                memory="files"
                limit={limit}
                menu={menu}
                {...(access.write ? {selected: marked, onSelect: setMarkedNames} : {})}
            />
            {matches.length > limit && (
                <Button className="mt-4" onClick={() => setRowLimit(limit + CHUNK_SIZE)}>
                    Show {Math.min(CHUNK_SIZE, matches.length - limit)} more of {matches.length}
                </Button>
            )}
            {truncated && (
                <p className="mt-3 text-ink-soft">
                    This folder holds more than 5,000 entries, and only the first of them are listed.
                </p>
            )}
        </>
    );
}

interface NameProps {
    readonly folder: string;
    readonly entry: Entry;
}

function EntryName({folder, entry}: NameProps): ReactElement {
    const {name, kind} = entry;
    const path: string = joinPath(folder, name);
    const icon: ReactElement = <Icon name={pickIcon(name, kind)} className="text-ink-mute" />;

    if (kind === "link" || kind === "other") {
        return (
            <span className="flex min-w-0 items-center gap-2 text-ink-soft">
                {icon}
                <span className="min-w-0 break-all">{name}</span>
                <span className="text-note text-ink-mute">
                    {kind === "link" ? "Link, which cannot be opened here" : "Special file"}
                </span>
            </span>
        );
    }

    return (
        <Link
            to="."
            search={previous => kind === "folder"
                ? {...previous, path, file: undefined}
                : {...previous, path: folder === "" ? undefined : folder, file: name}}
            data-entry={path}
            data-resource=""
            className="flex min-w-0 items-center gap-2 decoration-edge underline-offset-3 hover:underline"
        >
            {icon}
            <span className={`min-w-0 break-all ${kind === "folder" ? "font-medium" : ""}`}>{name}</span>
        </Link>
    );
}

/** Says where a live entry comes from, which decides what happens to a change that is made to it. */
export function nameSource({kind, managed}: Entry): string {
    if (!managed) {
        return "Instance only";
    }

    return kind === "folder" ? "Partly configuration" : "Configuration";
}

interface SourceProps {
    readonly entry: Entry;
    readonly unsaved: boolean;
    /** Whether the entry is a folder with a file inside it that was edited on the machine. */
    readonly edited: boolean;
}

function EntrySource({entry, unsaved, edited}: SourceProps): ReactElement {
    const {managed, drifted, rendered, protected: guarded} = entry;

    return (
        <span className="flex flex-wrap items-center gap-x-2">
            <span className={managed ? "" : "text-ink-mute"}>{nameSource(entry)}</span>
            {unsaved && <span className="text-note text-warn">Unsaved</span>}
            {drifted && !edited && <span className="text-note text-warn">Edited on the machine</span>}
            {edited && <span className="text-note text-warn">Contains edited files</span>}
            {guarded && <span className="text-note text-warn">Protected</span>}
            {rendered && <span className="text-note text-ink-mute">May contain secrets</span>}
        </span>
    );
}
