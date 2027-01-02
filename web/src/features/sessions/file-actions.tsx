import {useState} from "react";
import type {ReactElement} from "react";

import {Divider, Item} from "@/ui/menu";

import {
    CompressDialog,
    CopyDialog,
    DeleteDialog,
    ExtractDialog,
    ModeDialog,
    MoveDialog,
    type FilePlace,
} from "./file-dialogs";
import {checkArchive, joinPath} from "./file-path";
import type {SessionAccess} from "./session-access";
import type {Entry} from "./live-tree";

export type FileAction = "move" | "copy" | "mode" | "delete" | "compress" | "extract";

interface FileIntent {
    readonly action: FileAction;
    readonly entries: readonly Entry[];
    readonly place: FilePlace;
}

/** Whether the reader may receive the content of an entry. Protection hides some content that they could list. */
export function checkDownload({kind, rendered, preview}: Entry, {reveal}: SessionAccess): boolean {
    return kind === "file" && (!rendered || (reveal && preview === undefined));
}

export interface FileActions {
    readonly begin: (action: FileAction, entries: readonly Entry[], place: FilePlace) => void;
    readonly dialog: ReactElement | null;
}

/** Holds the dialog of a change, outside the menu or the row that asked for it. */
export function useFileActions(onDone: () => void): FileActions {
    const [intent, setFileIntent] = useState<FileIntent>();

    return {
        begin: (action, entries, place) => setFileIntent({action, entries, place}),
        dialog: intent === undefined
            ? null
            : <ActionDialog {...intent} onDone={onDone} onClose={() => setFileIntent(undefined)} />,
    };
}

interface DialogProps extends FileIntent {
    readonly onDone: () => void;
    readonly onClose: () => void;
}

function ActionDialog({action, entries, place, onDone, onClose}: DialogProps): ReactElement | null {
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

interface ItemsProps {
    readonly place: FilePlace;
    readonly entry: Entry;
    readonly onAct: (action: FileAction) => void;
    /** Opens the entry, where the menu is not already beside it. */
    readonly onOpen?: (() => void) | undefined;
    /** Opens the same path in the configuration, if it comes from there and the reader may see it. */
    readonly onConfigure?: (() => void) | undefined;
}

/** Everything that can be done to one live entry, for the menus of the tree, the explorer, and an open file. */
export function FileItems({place, entry, onAct, onOpen, onConfigure}: ItemsProps): ReactElement {
    const {access, folder, volume, download} = place;
    const {name, kind, managed} = entry;
    const path: string = joinPath(folder, name);
    const openable: boolean = kind === "file" || kind === "folder";

    return (
        <>
            {openable && onOpen !== undefined && (
                <Item icon={kind === "folder" ? "folder-open" : "right"} onSelect={onOpen}>
                    {kind === "folder" ? "Show this folder" : "Open"}
                </Item>
            )}
            {managed && onConfigure !== undefined && (
                <Item icon="revision" onSelect={onConfigure}>Show in the configuration</Item>
            )}
            <Item icon="copy" onSelect={() => void navigator.clipboard.writeText(path)}>Copy path</Item>
            {checkDownload(entry, access) && (
                <>
                    <Divider />
                    <Item icon="download" onSelect={() => download({path, volume})}>Download</Item>
                    <Item icon="copy" onSelect={() => download({path, volume, snapshot: true})}>
                        Download a snapshot
                    </Item>
                </>
            )}
            {kind === "folder" && (
                <>
                    <Divider />
                    <Item icon="download" onSelect={() => download({path, volume, archive: true})}>
                        Download as .tar.gz
                    </Item>
                </>
            )}
            {access.write && (
                <>
                    <Divider />
                    <Item icon="draft" onSelect={() => onAct("move")}>Rename or move</Item>
                    <Item icon="copy" onSelect={() => onAct("copy")}>Make a copy</Item>
                    <Item icon="settings" onSelect={() => onAct("mode")}>Change mode</Item>
                    <Item icon="archive" onSelect={() => onAct("compress")}>Compress</Item>
                    {kind === "file" && checkArchive(name) && (
                        <Item icon="asset" onSelect={() => onAct("extract")}>Extract</Item>
                    )}
                    <Divider />
                    <Item icon="remove" danger onSelect={() => onAct("delete")}>Delete</Item>
                </>
            )}
        </>
    );
}
