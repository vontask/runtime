import {Link} from "@tanstack/react-router";
import {useMemo, useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Button} from "@/ui/button";
import {Checkbox, Input} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Cell, Ledger} from "@/ui/ledger";
import {Divider, Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty} from "@/ui/notice";
import {Status} from "@/ui/status";

import {
    CompressDialog,
    CopyDialog,
    DeleteDialog,
    ExtractDialog,
    ModeDialog,
    MoveDialog,
    SELECTION_LIMIT,
    type FilePlace,
} from "./file-dialogs";
import {checkArchive, joinPath, writeSearch} from "./file-path";

type Entry = Schema<"FileEntry">;

/** Drawing thousands of rows at once makes the page slow, so a large folder is shown in parts. */
const CHUNK_SIZE = 200;

/** A folder with fewer entries than this can be taken in at a glance. */
const FILTER_THRESHOLD = 12;

const ORDER = new Intl.Collator("en-AU", {numeric: true});

export function sortEntries(entries: readonly Entry[]): readonly Entry[] {
    return entries.toSorted((left, right) => Number(right.kind === "folder") - Number(left.kind === "folder")
        || ORDER.compare(left.name, right.name));
}

type Action = "move" | "copy" | "mode" | "delete" | "compress" | "extract";

interface Intent {
    readonly action: Action;
    readonly entries: readonly Entry[];
}

interface ListProps {
    readonly place: FilePlace;
    readonly listing: Schema<"FileListing">;
}

export function FileList({place, listing}: ListProps): ReactElement {
    const {access} = place;
    const [filter, setNameFilter] = useState("");
    const [limit, setRowLimit] = useState(CHUNK_SIZE);
    const [marked, setMarkedNames] = useState<ReadonlySet<string>>(new Set());
    const [intent, setDialogIntent] = useState<Intent>();
    const entries: readonly Entry[] = useMemo(() => sortEntries(listing.entries), [listing.entries]);
    const needle: string = filter.trim().toLowerCase();
    const matches: readonly Entry[] = entries.filter(({name}) => name.toLowerCase().includes(needle));
    const shown: readonly Entry[] = matches.slice(0, limit);

    // An entry that a filter hides or that has disappeared does not count, so nothing out of sight is ever changed.
    const chosen: readonly Entry[] = matches.filter(({name}) => marked.has(name));

    function mark(name: string, added: boolean): void {
        const next = new Set(marked);

        if (added) {
            next.add(name);
        } else {
            next.delete(name);
        }

        setMarkedNames(next);
    }

    function close(): void {
        setDialogIntent(undefined);
    }

    function finish(): void {
        setMarkedNames(new Set());
    }

    if (entries.length === 0) {
        return (
            <Empty title="This folder is empty">
                {access.write && "Upload a file or create one, and it appears here."}
            </Empty>
        );
    }

    return (
        <>
            {(entries.length > FILTER_THRESHOLD || filter !== "") && (
                <div className="mb-2 w-64 max-w-full">
                    <Input
                        type="search"
                        aria-label="Filter by name"
                        placeholder="Filter by name"
                        value={filter}
                        onChange={event => setNameFilter(event.target.value)}
                    />
                </div>
            )}
            {access.write && chosen.length > 0 && (
                <div className="sticky top-0 z-10 mb-1 flex flex-wrap items-center gap-2 rounded-sm bg-here-wash px-3 py-1.5">
                    <span role="status" className="mr-auto">
                        {chosen.length} selected
                        {chosen.length > SELECTION_LIMIT && `, but at most ${SELECTION_LIMIT} can be changed at once`}
                    </span>
                    <Button
                        small
                        disabled={chosen.length > SELECTION_LIMIT}
                        onClick={() => setDialogIntent({action: "compress", entries: chosen})}
                    >
                        Compress
                    </Button>
                    <Button
                        small
                        tone="danger"
                        disabled={chosen.length > SELECTION_LIMIT}
                        onClick={() => setDialogIntent({action: "delete", entries: chosen})}
                    >
                        Delete
                    </Button>
                    <Button small tone="quiet" onClick={finish}>Clear selection</Button>
                </div>
            )}
            {matches.length === 0 && <p className="py-3 text-ink-mute">No name contains “{filter.trim()}”.</p>}
            {matches.length > 0 && (
                <Ledger
                    label="Files"
                    columns={place.volume === undefined
                        ? ["Name", "Source", "Size", "Modified", ""]
                        : ["Name", "Size", "Modified", ""]}
                >
                    {shown.map(entry => (
                        <FileRow
                            key={entry.name}
                            place={place}
                            entry={entry}
                            marked={marked.has(entry.name)}
                            onMark={added => mark(entry.name, added)}
                            onAct={action => setDialogIntent({action, entries: [entry]})}
                        />
                    ))}
                </Ledger>
            )}
            {matches.length > limit && (
                <Button className="mt-4" onClick={() => setRowLimit(limit + CHUNK_SIZE)}>
                    Show {Math.min(CHUNK_SIZE, matches.length - limit)} more of {matches.length}
                </Button>
            )}
            {listing.truncated && (
                <p className="mt-3 text-ink-soft">
                    This folder holds more than 5,000 entries, and only the first of them are listed.
                </p>
            )}
            {intent !== undefined && <EntryDialog place={place} intent={intent} onDone={finish} onClose={close} />}
        </>
    );
}

interface IntentProps {
    readonly place: FilePlace;
    readonly intent: Intent;
    readonly onDone: () => void;
    readonly onClose: () => void;
}

function EntryDialog({place, intent, onDone, onClose}: IntentProps): ReactElement | null {
    const {action, entries} = intent;
    const [entry] = entries;

    if (entry === undefined) {
        return null;
    }

    switch (action) {
        case "move":
            return <MoveDialog place={place} entry={entry} onDone={onDone} onClose={onClose} />;
        case "copy":
            return <CopyDialog place={place} entry={entry} onDone={onDone} onClose={onClose} />;
        case "mode":
            return <ModeDialog place={place} entry={entry} onDone={onDone} onClose={onClose} />;
        case "delete":
            return <DeleteDialog place={place} entries={entries} onDone={onDone} onClose={onClose} />;
        case "compress":
            return <CompressDialog place={place} entries={entries} onDone={onDone} onClose={onClose} />;
        case "extract":
            return <ExtractDialog place={place} entry={entry} onDone={onDone} onClose={onClose} />;
    }
}

interface RowProps {
    readonly place: FilePlace;
    readonly entry: Entry;
    readonly marked: boolean;
    readonly onMark: (marked: boolean) => void;
    readonly onAct: (action: Action) => void;
}

function FileRow({place, entry, marked, onMark, onAct}: RowProps): ReactElement {
    const {access, folder, volume, download} = place;
    const {name, kind, size, modifiedAt, drifted, rendered, protected: guarded} = entry;
    const path: string = joinPath(folder, name);
    const downloadable: boolean = kind === "file" && (!rendered || (access.reveal && entry.preview === undefined));
    const offered: boolean = downloadable || kind === "folder" || access.write;

    return (
        <tr>
            <Cell>
                <span className="flex items-start">
                    {access.write && (
                        <Checkbox
                            label={<span className="sr-only">Select {name}</span>}
                            checked={marked}
                            onChange={onMark}
                        />
                    )}
                    <EntryName place={place} entry={entry} />
                </span>
            </Cell>
            {volume === undefined && (
                <Cell label="Source">
                    <EntrySource entry={entry} />
                    {drifted && (
                        <span className="block"><Status tone="warning">Edited on the machine</Status></span>
                    )}
                    {guarded && (
                        <span className="block"><Status tone="warning">Protected</Status></span>
                    )}
                </Cell>
            )}
            {kind === "file"
                ? <Cell label="Size"><span className="whitespace-nowrap">{formatBytes(size)}</span></Cell>
                : <Cell />}
            <Cell label="Modified"><Moment at={modifiedAt} /></Cell>
            <Cell>
                {offered && (
                    <Menu trigger={<Button small tone="quiet" icon="more" aria-label={`Actions for ${name}`} />}>
                        {downloadable && (
                            <>
                                <Item icon="download" onSelect={() => download({path, volume})}>Download</Item>
                                <Item icon="copy" onSelect={() => download({path, volume, snapshot: true})}>
                                    Download a snapshot
                                </Item>
                            </>
                        )}
                        {kind === "folder" && (
                            <Item icon="download" onSelect={() => download({path, volume, archive: true})}>
                                Download as .tar.gz
                            </Item>
                        )}
                        {access.write && (
                            <>
                                <Item icon="draft" onSelect={() => onAct("move")}>Rename or move</Item>
                                <Item icon="copy" onSelect={() => onAct("copy")}>Copy</Item>
                                <Item icon="settings" onSelect={() => onAct("mode")}>Change mode</Item>
                                <Item icon="archive" onSelect={() => onAct("compress")}>Compress</Item>
                                {kind === "file" && checkArchive(name) && (
                                    <Item icon="asset" onSelect={() => onAct("extract")}>Extract</Item>
                                )}
                                <Divider />
                                <Item icon="remove" danger onSelect={() => onAct("delete")}>Delete</Item>
                            </>
                        )}
                    </Menu>
                )}
            </Cell>
        </tr>
    );
}

interface NameProps {
    readonly place: FilePlace;
    readonly entry: Entry;
}

function EntryName({place, entry}: NameProps): ReactElement {
    const {instance, folder, volume} = place;
    const {slug} = useWorkspace();
    const {name, kind, rendered, protected: guarded} = entry;
    const path: string = joinPath(folder, name);

    if (kind === "link" || kind === "other") {
        return (
            <span className="mt-0.5 flex min-w-0 gap-2 text-ink-soft">
                <Icon name={kind === "link" ? "link" : "warning"} className="mt-0.5" />
                <span className="min-w-0">
                    <span className="font-mono text-code break-all">{name}</span>
                    <span className="block text-note text-ink-mute">
                        {kind === "link" ? "Link, which cannot be opened here" : "Special file"}
                    </span>
                </span>
            </span>
        );
    }

    return (
        <Link
            to="/$workspace/instances/$instanceId/$view"
            params={{workspace: slug, instanceId: instance.id, view: "files"}}
            search={previous => ({
                env: previous.env,
                ...(kind === "folder" ? writeSearch({path, volume}) : writeSearch({path: folder, volume}, name)),
            })}
            data-entry={name}
            className="mt-0.5 flex min-w-0 gap-2 decoration-edge underline-offset-3 hover:underline"
        >
            <Icon name={kind === "folder" ? "group" : rendered || guarded ? "lock" : "file"} className="mt-0.5 text-ink-mute" />
            <span className={`font-mono text-code break-all ${kind === "folder" ? "font-semibold" : ""}`}>
                {name}{kind === "folder" && "/"}
            </span>
        </Link>
    );
}

/** Says where a file comes from, which decides what happens to a change that is made to it. */
function EntrySource({entry}: {readonly entry: Entry}): ReactElement {
    const {kind, managed, rendered} = entry;

    if (!managed) {
        return <span className="text-ink-mute">Instance</span>;
    }

    return (
        <>
            {kind === "folder" ? "Partly configuration" : "Configuration"}
            {rendered && <span className="block text-note text-ink-mute">May contain secrets</span>}
        </>
    );
}
