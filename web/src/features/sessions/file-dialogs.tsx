import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, ApiError, isCode, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import type {ButtonTone} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input} from "@/ui/field";
import {useToast} from "@/ui/toast";

import {
    checkArchive,
    checkFetchURL,
    checkName,
    cleanFolder,
    formatMode,
    joinPath,
    nameRoot,
    parseMode,
} from "./file-path";
import type {StartDownload} from "./file-download";
import type {UploadChoices} from "./file-upload";
import {ConfigurationLink, ManagedNotice} from "./managed-notice";
import type {SessionAccess} from "./session-access";
import {explainSession} from "./session-text";

type Entry = Schema<"FileEntry">;
type Change = Schema<"FileChange">;

/** What every dialog needs to know about where it acts. */
export interface FilePlace {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
    readonly folder: string;
    /** The volume that holds the folder, or undefined for the live directory. */
    readonly volume: string | undefined;
    readonly download: StartDownload;
}

interface DialogProps {
    readonly place: FilePlace;
    readonly onClose: () => void;
}

interface ChangeProps extends DialogProps {
    readonly title: string;
    readonly action: string;
    readonly tone?: ButtonTone;
    /** The change reaches files that the active release owns, as far as the listing shows. */
    readonly managed?: boolean;
    readonly several?: boolean;
    /** The path whose configuration the notice offers to change. */
    readonly path?: string | undefined;
    /** Identifies what would be sent. An answer about something else no longer applies. */
    readonly subject: string;
    readonly blocked?: boolean;
    /** Offers to replace what already exists. */
    readonly replaceable?: boolean;
    readonly send: (choices: UploadChoices) => Promise<Change>;
    /** Says what was done. */
    readonly describe: (change: Change) => string;
    readonly onDone?: () => void;
    readonly children: ReactNode;
}

/** The part shared by every change: consent for managed files, replacing what exists, and explaining a refusal. */
function ChangeDialog(props: ChangeProps): ReactElement {
    const {place, title, action, tone, managed = false, several = false, path, subject, blocked = false} = props;
    const {replaceable = false, send, describe, onDone, onClose, children} = props;
    const {instance, access} = place;
    const {id} = useWorkspace();
    const [refusal, setChangeRefusal] = useState<{readonly subject: string; readonly error: Error}>();
    const client = useQueryClient();
    const announce = useToast();

    const error: Error | undefined = refusal?.subject === subject ? refusal.error : undefined;
    const owned: boolean = managed || isCode(error, "path_managed");
    const exists: boolean = replaceable && isCode(error, "file_exists");

    const mutation = useMutation({
        mutationFn: () => send({managed: owned, replace: exists}),
        onSuccess: change => {
            announce(describe(change));
            onDone?.();
            onClose();
        },
        onError: failure => setChangeRefusal({subject, error: failure}),
        // A lost answer does not mean that nothing changed.
        onSettled: () => client.invalidateQueries({queryKey: ["live", id, instance.id, "listing"]}),
    });

    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action={exists ? "Replace" : action}
                tone={exists ? "danger" : tone ?? "primary"}
                busy={mutation.isPending}
                blocked={blocked || (owned && !access.configure)}
                error={null}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {children}
                {owned && <ManagedNotice instance={instance} access={access} several={several} path={path} />}
                {error !== undefined && !isCode(error, "path_managed") && (
                    <ChangeRefusal error={error} exists={exists} instance={instance} />
                )}
            </Form>
        </Dialog>
    );
}

interface RefusalProps {
    readonly error: Error;
    readonly exists?: boolean;
    readonly instance: Schema<"Instance">;
}

export function ChangeRefusal({error, exists = false, instance}: RefusalProps): ReactElement {
    const {title, detail} = explainSession(error);

    return (
        <div role="alert" className="rounded-sm bg-fail-wash px-3 py-2.5">
            <p className="font-medium text-fail">{title}</p>
            <p className="text-ink-soft">
                {exists
                    ? "You can choose another name, or replace the existing file. Its content is then lost."
                    : detail}
            </p>
            {error instanceof ApiError && error.code === "approval_required" && (
                <p className="mt-2"><ConfigurationLink instance={instance} /></p>
            )}
        </div>
    );
}

interface CreateProps extends DialogProps {
    readonly kind: "file" | "folder";
    readonly onCreated: (path: string) => void;
}

export function CreateDialog({place, kind, onCreated, onClose}: CreateProps): ReactElement {
    const {id} = useWorkspace();
    const [name, setEntryName] = useState("");
    const path: string = joinPath(place.folder, name.trim());
    const mistake: string | undefined = checkName(name.trim());
    const params = {path: {workspaceId: id, instanceId: place.instance.id}, query: {volume: place.volume}};

    return (
        <ChangeDialog
            place={place}
            title={kind === "file" ? "New file" : "New folder"}
            action="Create"
            subject={path}
            path={path}
            blocked={name.trim() === "" || mistake !== undefined}
            send={({managed}) => unwrap(kind === "file"
                ? api.PUT("/workspaces/{workspaceId}/instances/{instanceId}/files/text", {
                    params,
                    body: {path, content: "", managed, replace: false},
                })
                : api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/folders", {params, body: {path}}))}
            describe={() => `${name.trim()} created`}
            onDone={() => onCreated(path)}
            onClose={onClose}
        >
            <Field
                label="Name"
                error={mistake}
                hint={`In ${place.folder === "" ? nameRoot(place.volume) : place.folder}.`}
            >
                {links => (
                    <Input
                        {...links}
                        code
                        autoFocus
                        maxLength={255}
                        value={name}
                        onChange={event => setEntryName(event.target.value)}
                    />
                )}
            </Field>
        </ChangeDialog>
    );
}

interface EntryProps extends DialogProps {
    readonly entry: Entry;
    readonly onDone?: () => void;
}

export function MoveDialog({place, entry, onDone, onClose}: EntryProps): ReactElement {
    const {id} = useWorkspace();
    const [name, setEntryName] = useState(entry.name);
    const [folder, setTargetFolder] = useState(place.folder);
    const path: string = joinPath(place.folder, entry.name);
    const target: string = joinPath(cleanFolder(folder), name.trim());
    const mistake: string | undefined = checkName(name.trim());

    return (
        <ChangeDialog
            place={place}
            title={`Rename or move ${entry.name}`}
            action={cleanFolder(folder) === place.folder ? "Rename" : "Move"}
            managed={entry.managed}
            several={entry.kind === "folder"}
            path={path}
            subject={target}
            replaceable
            blocked={name.trim() === "" || mistake !== undefined || target === path}
            send={choices => unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/move", {
                params: {path: {workspaceId: id, instanceId: place.instance.id}, query: {volume: place.volume}},
                body: {path, target, ...choices},
            }))}
            describe={() => `${entry.name} is now ${target}`}
            {...(onDone === undefined ? {} : {onDone})}
            onClose={onClose}
        >
            <Field label="Name" error={mistake}>
                {links => (
                    <Input
                        {...links}
                        code
                        autoFocus
                        maxLength={255}
                        value={name}
                        onChange={event => setEntryName(event.target.value)}
                    />
                )}
            </Field>
            <Field label="Folder" hint={`The folder must exist. Leave this empty for ${nameRoot(place.volume)}.`}>
                {links => (
                    <Input
                        {...links}
                        code
                        maxLength={1024}
                        value={folder}
                        onChange={event => setTargetFolder(event.target.value)}
                    />
                )}
            </Field>
        </ChangeDialog>
    );
}

export function CopyDialog({place, entry, onDone, onClose}: EntryProps): ReactElement {
    const {id} = useWorkspace();
    const [name, setEntryName] = useState(entry.name);
    const [folder, setTargetFolder] = useState(place.folder);
    const path: string = joinPath(place.folder, entry.name);
    const target: string = joinPath(cleanFolder(folder), name.trim());
    const mistake: string | undefined = checkName(name.trim());
    const same: boolean = target === path;
    const blocked: boolean = name.trim() === "" || mistake !== undefined || same;

    return (
        <ChangeDialog
            place={place}
            title={`Copy ${entry.name}`}
            action="Copy"
            managed={entry.managed}
            several={entry.kind === "folder"}
            path={path}
            subject={target}
            replaceable
            blocked={blocked}
            send={choices => unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/copy", {
                params: {path: {workspaceId: id, instanceId: place.instance.id}, query: {volume: place.volume}},
                body: {path, target, ...choices},
            }))}
            describe={() => `${entry.name} copied to ${target}`}
            {...(onDone === undefined ? {} : {onDone})}
            onClose={onClose}
        >
            <Field
                label="Name"
                error={mistake ?? (same ? "Choose a different name or folder." : undefined)}
            >
                {links => (
                    <Input
                        {...links}
                        code
                        autoFocus
                        maxLength={255}
                        value={name}
                        onChange={event => setEntryName(event.target.value)}
                    />
                )}
            </Field>
            <Field label="Folder" hint={`The folder must exist. Leave this empty for ${nameRoot(place.volume)}.`}>
                {links => (
                    <Input
                        {...links}
                        code
                        maxLength={1024}
                        value={folder}
                        onChange={event => setTargetFolder(event.target.value)}
                    />
                )}
            </Field>
            <p className="text-ink-soft">
                Links are never followed. If the source contains a link or a special file, nothing is copied.
            </p>
        </ChangeDialog>
    );
}

export function FetchDialog({place, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [address, setAddress] = useState("");
    const [name, setEntryName] = useState("");
    const trimmed: string = name.trim();

    const target: string = trimmed === ""
        ? (place.folder === "" ? "" : `${place.folder}/`)
        : joinPath(place.folder, trimmed);

    const urlMistake: string | undefined = checkFetchURL(address);

    const nameMistake: string | undefined = trimmed === "" ? undefined : checkName(trimmed);

    return (
        <ChangeDialog
            place={place}
            title="Fetch from URL"
            action="Fetch"
            path={target === "" ? place.folder : target}
            subject={`${address.trim()}:${target}`}
            replaceable
            blocked={urlMistake !== undefined || nameMistake !== undefined}
            send={choices => unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/fetch", {
                params: {path: {workspaceId: id, instanceId: place.instance.id}, query: {volume: place.volume}},
                body: {url: address.trim(), path: target, ...choices},
            }))}
            describe={() => trimmed === ""
                ? `Fetched into ${place.folder === "" ? nameRoot(place.volume) : place.folder}`
                : `${trimmed} fetched`}
            onClose={onClose}
        >
            <Field
                label="Address"
                error={address.trim() === "" ? undefined : urlMistake}
                hint="A public HTTP or HTTPS address. Runtime downloads it from the instance's machine."
            >
                {links => (
                    <Input
                        {...links}
                        type="url"
                        autoFocus
                        maxLength={4096}
                        placeholder="https://example.com/file.jar"
                        value={address}
                        onChange={event => setAddress(event.target.value)}
                    />
                )}
            </Field>
            <Field
                label="File name"
                error={nameMistake}
                hint="Leave this empty to use the last part of the address. Otherwise it is saved in this folder."
            >
                {links => (
                    <Input
                        {...links}
                        code
                        maxLength={255}
                        value={name}
                        onChange={event => setEntryName(event.target.value)}
                    />
                )}
            </Field>
            <p className="text-ink-soft">
                Local, private, and reserved network addresses are refused, including after a redirect. An archive is
                saved as a file and is not extracted.
            </p>
        </ChangeDialog>
    );
}

export function ModeDialog({place, entry, onDone, onClose}: EntryProps): ReactElement {
    const {id} = useWorkspace();
    const current: string = formatMode(entry.mode);
    const [mode, setMode] = useState(current);
    const parsed: number | undefined = parseMode(mode);
    const path: string = joinPath(place.folder, entry.name);
    const mistake: string | undefined = parsed === undefined ? "Use three octal digits from 000 to 777." : undefined;

    return (
        <ChangeDialog
            place={place}
            title={`Change mode of ${entry.name}`}
            action="Change mode"
            managed={entry.managed}
            several={entry.kind === "folder"}
            path={path}
            subject={`${path}:${mode}`}
            blocked={mistake !== undefined}
            send={({managed}) => unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/mode", {
                params: {path: {workspaceId: id, instanceId: place.instance.id}, query: {volume: place.volume}},
                body: {path, mode: parsed ?? 0, managed},
            }))}
            describe={() => `Mode of ${entry.name} is now ${formatMode(parsed ?? 0)}`}
            {...(onDone === undefined ? {} : {onDone})}
            onClose={onClose}
        >
            <Field label="Mode" error={mistake} hint={`Currently ${current}. Three octal digits, from 000 to 777.`}>
                {links => (
                    <Input
                        {...links}
                        code
                        autoFocus
                        maxLength={3}
                        value={mode}
                        onChange={event => setMode(event.target.value)}
                    />
                )}
            </Field>
            <p className="text-ink-soft">
                Ownership is not changed. Special bits such as setuid are not set here.
            </p>
        </ChangeDialog>
    );
}

interface SelectionProps extends DialogProps {
    readonly entries: readonly Entry[];
    readonly onDone: () => void;
}

/** One request can name at most this many entries. */
export const SELECTION_LIMIT = 100;

function nameEntries(entries: readonly Entry[]): string {
    return entries.length === 1 ? entries[0]?.name ?? "" : `${entries.length} entries`;
}

export function DeleteDialog({place, entries, onDone, onClose}: SelectionProps): ReactElement {
    const {id} = useWorkspace();
    const paths: string[] = entries.map(entry => joinPath(place.folder, entry.name));
    const folders: boolean = entries.some(entry => entry.kind === "folder");
    const title: string = nameEntries(entries);

    return (
        <ChangeDialog
            place={place}
            title={`Delete ${title}?`}
            action="Delete"
            tone="danger"
            managed={entries.some(entry => entry.managed)}
            several={entries.length > 1 || folders}
            path={paths[0]}
            subject="delete"
            send={({managed}) => unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/delete", {
                params: {path: {workspaceId: id, instanceId: place.instance.id}, query: {volume: place.volume}},
                body: {paths, managed},
            }))}
            describe={() => `${title} deleted`}
            onDone={onDone}
            onClose={onClose}
        >
            <p>
                {folders && "Folders are deleted with everything in them. "}
                Runtime keeps no copy, so this cannot be undone.
            </p>
            {entries.length > 1 && (
                <ul className="max-h-40 overflow-y-auto rounded-sm bg-sunk px-3 py-2 font-mono text-code break-all">
                    {entries.map(entry => <li key={entry.name}>{entry.name}{entry.kind === "folder" && "/"}</li>)}
                </ul>
            )}
        </ChangeDialog>
    );
}

export function CompressDialog({place, entries, onDone, onClose}: SelectionProps): ReactElement {
    const {id} = useWorkspace();
    const [name, setArchiveName] = useState(`${entries.length === 1 ? entries[0]?.name ?? "files" : "files"}.zip`);
    const target: string = joinPath(place.folder, name.trim());

    const mistake: string | undefined = checkName(name.trim())
        ?? (checkArchive(name.trim())
            ? undefined
            : "End the name in .zip, .tar.gz, or .tgz, which decides the format.");

    return (
        <ChangeDialog
            place={place}
            title={`Compress ${nameEntries(entries)}`}
            action="Compress"
            subject={target}
            replaceable
            blocked={mistake !== undefined}
            send={({replace}) => unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/compress", {
                params: {path: {workspaceId: id, instanceId: place.instance.id}, query: {volume: place.volume}},
                body: {paths: entries.map(entry => joinPath(place.folder, entry.name)), target, replace},
            }))}
            describe={({skipped}) => skipped === 0
                ? `${name.trim()} created`
                : `${name.trim()} created. Left out: ${skipped} ${skipped === 1 ? "entry" : "entries"}`}
            onDone={onDone}
            onClose={onClose}
        >
            <Field label="Archive" error={name === "" ? undefined : mistake} hint="Created in this folder.">
                {links => (
                    <Input
                        {...links}
                        code
                        autoFocus
                        maxLength={255}
                        value={name}
                        onChange={event => setArchiveName(event.target.value)}
                    />
                )}
            </Field>
            <p className="text-ink-soft">
                Links and special files are left out
                {place.access.reveal ? "." : ", and so are files that may contain secrets."}
            </p>
        </ChangeDialog>
    );
}

export function ExtractDialog({place, entry, onDone, onClose}: EntryProps): ReactElement {
    const {id} = useWorkspace();
    const [folder, setTargetFolder] = useState(place.folder);
    const [replace, setReplaceFiles] = useState(false);
    const target: string = cleanFolder(folder);

    return (
        <ChangeDialog
            place={place}
            title={`Extract ${entry.name}`}
            action="Extract"
            several
            subject={`${replace}:${target}`}
            send={({managed}) => unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/files/extract", {
                params: {path: {workspaceId: id, instanceId: place.instance.id}, query: {volume: place.volume}},
                body: {path: joinPath(place.folder, entry.name), target, replace, managed},
            }))}
            describe={({changed}) => `${changed} ${changed === 1 ? "file" : "files"} extracted from ${entry.name}`}
            {...(onDone === undefined ? {} : {onDone})}
            onClose={onClose}
        >
            <Field label="Folder" hint={`Leave this empty for ${nameRoot(place.volume)}.`}>
                {links => (
                    <Input
                        {...links}
                        code
                        autoFocus
                        maxLength={1024}
                        value={folder}
                        onChange={event => setTargetFolder(event.target.value)}
                    />
                )}
            </Field>
            <Checkbox
                label="Replace files that already exist"
                note="Otherwise nothing is extracted if one of them does."
                checked={replace}
                onChange={setReplaceFiles}
            />
        </ChangeDialog>
    );
}
