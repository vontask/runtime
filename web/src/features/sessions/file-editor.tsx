import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useEffect, useRef, useState} from "react";
import type {KeyboardEvent, ReactElement, ReactNode} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {listingQuery, textQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {FileCrumbs, listSteps} from "@/features/files/file-crumbs";
import {
    keepPlace,
    nameOwner,
    useCleanup,
    useKeep,
    useKept,
    useUnsaved,
    type FileKeep,
} from "@/features/files/file-keep";
import {Button} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Copy} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {Menu} from "@/ui/menu";
import {Empty, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {FileItems, type FileActions} from "./file-actions";
import {ChangeRefusal, type FilePlace} from "./file-dialogs";
import {
    acceptSave,
    buildWrite,
    detectEnding,
    editDraft,
    isDirty,
    keepText,
    openDraft,
    raiseConflict,
    restoreLines,
    resumeDraft,
    showLines,
    TEXT_LIMIT,
    type FileDraft,
    type FileVersion,
    type LineEnding,
} from "./file-draft";
import {joinPath} from "./file-path";
import type {Entry} from "./live-tree";
import {ConfigurationLink} from "./managed-notice";
import type {SessionAccess} from "./session-access";
import {SessionNotice, SessionRefusal} from "./session-notice";

interface PageProps {
    readonly place: FilePlace;
    readonly name: string;
    readonly actions: FileActions;
    /** Opens the same path in the configuration. Undefined for somebody who cannot read it, and in a volume. */
    readonly onConfigure: (() => void) | undefined;
}

/** Names the unsaved text of one live file, so that it is found again after another file was open. */
export function nameLive(volume: string | undefined, path: string): string {
    return nameOwner("live", volume, path);
}

/** Opens one file. Nothing that may hold secrets is requested before the reader asks for it. */
export function FilePage({place, name, actions, onConfigure}: PageProps): ReactElement {
    const {instance, access, folder, volume} = place;
    const {id} = useWorkspace();
    const path: string = joinPath(folder, name);
    const owner: string = nameLive(volume, path);
    const [revealed, setContentRevealed] = useKept(owner, "revealed", () => false);
    const listing = useQuery(listingQuery(id, instance.id, {path: folder, volume}));
    const entry: Entry | undefined = listing.data?.entries.find(item => item.name === name);
    const secret: boolean = entry?.rendered === true;
    const reveal: boolean = access.reveal && entry?.preview === undefined;
    const readable: boolean = listing.data !== undefined && (!secret || (reveal && revealed));
    const text = useQuery({...textQuery(id, instance.id, {path, volume}), enabled: readable});

    useCleanup(owner);

    // A file beyond the end of a shortened listing may still exist, and the answer to its text tells.
    const absent: boolean = (listing.data !== undefined && entry === undefined && !listing.data.truncated)
        || isCode(text.error, "file_not_found")
        || isCode(listing.error, "file_not_found");

    const crumbs: ReactElement = (
        <>
            <FileCrumbs steps={listSteps(volume ?? "All files", path)} name={name} place={path} />
            <Copy value={path} label="Copy path" />
        </>
    );

    const items: ReactNode = entry !== undefined && (
        <FileItems
            place={place}
            entry={entry}
            onAct={action => actions.begin(action, [entry], place)}
            onConfigure={onConfigure}
        />
    );

    const menu: ReactNode = entry !== undefined && (
        <Menu trigger={<Button small tone="quiet" icon="more" aria-label={`Actions for ${name}`} />}>{items}</Menu>
    );

    function frame(content: ReactNode): ReactElement {
        return (
            <article className="min-h-0 flex-1 overflow-y-auto">
                <FileHeader crumbs={crumbs}>{menu}</FileHeader>
                <div className="px-4 py-2">{content}</div>
            </article>
        );
    }

    if (text.data !== undefined && readable) {
        return (
            <FileEditor
                place={place}
                owner={owner}
                path={path}
                opened={text.data}
                crumbs={crumbs}
                menu={menu}
                items={items}
            />
        );
    }

    if (absent) {
        return frame(
            <Empty
                title={`This file isn’t on ${volume === undefined ? instance.name : `the volume ${volume}`}`}
                action={onConfigure !== undefined && (
                    <Button onClick={onConfigure}>Look in the configuration</Button>
                )}
            >
                {onConfigure === undefined
                    ? "It may have been deleted or renamed since this address was opened."
                    : "It may have been deleted or renamed, or it is in the configuration and was never deployed here."}
            </Empty>,
        );
    }

    if (listing.error !== null) {
        return frame(<SessionRefusal error={listing.error} retry={listing.refetch} />);
    }

    if (secret && !readable) {
        return frame(
            <div className="max-w-xl py-6">
                <p className="text-lead font-semibold">This file may contain secrets</p>
                <p className="mt-1 text-ink-soft">
                    Runtime wrote variables into it when it was deployed.
                    {reveal
                        ? " Opening it shows them on your screen, and the activity log records that you did."
                        : " Your role does not allow you to reveal secret values, so its content stays hidden."}
                </p>
                {entry?.preview && <code>{entry.preview}</code>}
                {reveal && (
                    <Button icon="reveal" className="mt-4" onClick={() => setContentRevealed(true)}>
                        Show the content
                    </Button>
                )}
            </div>,
        );
    }

    if (text.error !== null) {
        return frame(
            <SessionRefusal
                error={text.error}
                retry={text.refetch}
                action={isCode(text.error, "file_not_text", "file_too_large") && (
                    <Button icon="download" onClick={() => place.download({path, volume})}>Download</Button>
                )}
            />,
        );
    }

    return frame(<Pending rows={8} label="Loading the file" />);
}

interface HeaderProps {
    readonly crumbs: ReactNode;
    readonly children: ReactNode;
}

function FileHeader({crumbs, children}: HeaderProps): ReactElement {
    return (
        <header className="flex min-h-10 flex-wrap items-center gap-x-2 gap-y-1 border-b border-rule px-3 py-1">
            {crumbs}
            <span className="ml-auto flex items-center gap-1">{children}</span>
        </header>
    );
}

interface EditorProps {
    readonly place: FilePlace;
    readonly owner: string;
    readonly path: string;
    readonly opened: Schema<"FileText">;
    readonly crumbs: ReactNode;
    readonly menu: ReactNode;
    /** The entries of that menu, which the editor offers as well. */
    readonly items: ReactNode;
}

function FileEditor({place, owner, path, opened, crumbs, menu, items}: EditorProps): ReactElement {
    const {instance, access, volume} = place;
    const {id} = useWorkspace();
    const {managed, drifted} = opened.entry;
    const keep: FileKeep = useKeep();

    const [draft, setFileDraft] = useKept<FileDraft>(
        owner,
        "draft",
        () => openDraft(opened),
        kept => resumeDraft(kept, opened),
    );

    /** Grows when the editor has to start again with another text. */
    const [edition, setEditorEdition] = useState(0);
    const [consented, setChangeConsent] = useKept(owner, "consented", () => false);
    const [owned, setFileOwned] = useState(managed);
    const [intent, setDialogIntent] = useState<"reload" | "discard">();
    const client = useQueryClient();
    const announce = useToast();

    const query = textQuery(id, instance.id, {path, volume});
    const ending: LineEnding = detectEnding(draft.base?.content ?? opened.content);
    const writable: boolean = access.write && (!owned || (access.configure && consented));
    const dirty: boolean = isDirty(draft);
    const size: number = dirty ? new TextEncoder().encode(draft.text).length : 0;

    useUnsaved(owner, dirty);

    /** Reads what the machine holds now. A file that was deleted has no version. */
    async function fetchRival(): Promise<FileVersion | undefined> {
        try {
            return await client.fetchQuery({...query, staleTime: 0});
        } catch (error) {
            if (isCode(error, "file_not_found")) {
                return undefined;
            }

            throw error;
        }
    }

    const save = useMutation({
        mutationFn: async ({content, expected}: ReturnType<typeof buildWrite>) => {
            try {
                const change = await unwrap(api.PUT("/workspaces/{workspaceId}/instances/{instanceId}/files/text", {
                    params: {path: {workspaceId: id, instanceId: instance.id}, query: {volume}},
                    body: {
                        path,
                        content,
                        managed: owned,
                        replace: false,
                        ...(expected === undefined ? {} : {expected}),
                    },
                }));

                return {saved: {content, digest: change.digest ?? ""}};
            } catch (error) {
                // Somebody else changed, deleted, or created the file. What they left decides what can be offered.
                if (isCode(error, "file_changed", "file_not_found", "file_exists")) {
                    return {rival: {version: await fetchRival()}};
                }

                throw error;
            }
        },
        onSuccess: ({saved, rival}) => {
            if (rival !== undefined) {
                setFileDraft(current => raiseConflict(current, rival.version));
                setEditorEdition(current => current + 1);

                return;
            }

            setFileDraft(current => acceptSave(current, saved));

            announce(`${path} saved`);
        },
        onError: error => isCode(error, "path_managed") && setFileOwned(true),
        onSettled: () => client.invalidateQueries({queryKey: ["live", id, instance.id, "listing"]}),
    });

    const reload = useMutation({
        mutationFn: () => client.fetchQuery({...query, staleTime: 0}),
        onSuccess: replaceText,
    });

    function replaceText(version: FileVersion): void {
        setFileDraft(openDraft(version));
        setEditorEdition(current => current + 1);
        setDialogIntent(undefined);

        save.reset();
    }

    function submit(): void {
        if (writable && dirty && !save.isPending && size <= TEXT_LIMIT && draft.rival === undefined) {
            save.mutate(buildWrite(draft));
        }
    }

    function handleKeys(event: KeyboardEvent): void {
        if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "s") {
            event.preventDefault();

            submit();
        }
    }

    const {rival} = draft;
    const theirs: FileVersion | undefined = rival?.version;
    const refusal: Error | null = save.error ?? reload.error;

    return (
        <article className="flex min-h-0 flex-1 flex-col" onKeyDown={handleKeys}>
            <FileHeader crumbs={crumbs}>
                <span role="status" className="mr-1">
                    {rival === undefined && dirty && <Status tone="waiting">Unsaved changes</Status>}
                </span>
                {rival === undefined && (
                    <Button
                        small
                        tone="quiet"
                        icon="restart"
                        aria-label="Reload"
                        title="Reload"
                        busy={reload.isPending}
                        onClick={() => dirty ? setDialogIntent("reload") : reload.mutate()}
                    />
                )}
                {menu}
                {access.write && rival === undefined && (
                    <Button
                        small
                        tone="primary"
                        busy={save.isPending}
                        disabled={!writable || !dirty || size > TEXT_LIMIT}
                        onClick={submit}
                    >
                        Save
                    </Button>
                )}
            </FileHeader>
            <SourceLine
                instance={instance}
                access={access}
                volume={volume}
                path={path}
                owned={owned}
                drifted={drifted}
                consented={consented}
                onConsent={() => setChangeConsent(true)}
            />
            <div className="grid gap-2 px-3 py-2 empty:hidden">
                {size > TEXT_LIMIT && (
                    <SessionNotice tone="warning" title="This text is too large to save">
                        A file can be edited here up to 1 MiB. Shorten the text, or upload it as a file instead.
                    </SessionNotice>
                )}
                {refusal !== null && !isCode(refusal, "path_managed") && (
                    <ChangeRefusal error={refusal} instance={instance} />
                )}
                {rival !== undefined && (
                    <ConflictNotice
                        theirs={theirs}
                        onKeep={() => {
                            const next: FileDraft = keepText(draft);

                            setFileDraft(next);
                            setEditorEdition(current => current + 1);

                            save.mutate(buildWrite(next));
                        }}
                        onDiscard={() => setDialogIntent("discard")}
                    />
                )}
                {ending === "mixed" && writable && (
                    <p className="text-note text-ink-mute">
                        This file mixes line endings. They are kept as they are, and each extra one is shown as a dot.
                    </p>
                )}
            </div>
            <div className="min-h-0 flex-1">
                <CodeView
                    key={`${edition}:${String(writable)}`}
                    fill
                    label={`Content of ${path}`}
                    items={items}
                    path={path}
                    exact={ending === "mixed"}
                    position={keepPlace(keep, path)}
                    value={showLines(draft.text, ending)}
                    original={theirs === undefined ? undefined : showLines(theirs.content, ending)}
                    onChange={writable
                        ? text => setFileDraft(current => editDraft(current, restoreLines(text, ending)))
                        : undefined}
                />
            </div>
            {intent !== undefined && (
                <DiscardDialog
                    title={intent === "reload" ? "Reload the file?" : "Use the other version?"}
                    action={intent === "reload" ? "Reload" : "Use the other version"}
                    busy={reload.isPending}
                    onConfirm={() => theirs === undefined ? reload.mutate() : replaceText(theirs)}
                    onClose={() => setDialogIntent(undefined)}
                />
            )}
        </article>
    );
}

interface SourceProps {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
    readonly volume: string | undefined;
    readonly path: string;
    readonly owned: boolean;
    readonly drifted: boolean;
    readonly consented: boolean;
    readonly onConsent: () => void;
}

/** Says in one line where a live file comes from and what becomes of an edit, and offers the change that lasts. */
function SourceLine(props: SourceProps): ReactElement {
    const {instance, access, volume, path, owned, drifted, consented, onConsent} = props;
    const offered: boolean = owned && access.write && access.configure && !consented;
    // A narrow window leaves the height to the text when there is nothing to decide or to be careful about.
    const quiet: boolean = !owned && !drifted && access.write;

    function explain(): string {
        if (volume !== undefined) {
            return "This file belongs to the volume, and no deployment changes it.";
        }

        if (!owned) {
            return "This file isn’t part of the configuration, so deployments leave it alone.";
        }

        if (access.write && !access.configure) {
            return "This file comes from the configuration, which your role does not allow you to change.";
        }

        return consented
            ? `You are editing the copy on ${instance.name} only. The next deployment replaces it.`
            : "This file comes from the configuration. An edit made here lasts only until the next deployment.";
    }

    return (
        <div
            className={`flex min-h-8 flex-wrap items-center gap-x-4 gap-y-1 border-b border-rule px-3 py-1 text-note ${owned && access.write ? "bg-warn-wash" : "text-ink-soft"} ${quiet ? "max-md:hidden" : ""}`}
        >
            {drifted && <Status tone="warning">Edited on the machine</Status>}
            <span className="min-w-0 flex-1 basis-64">
                {explain()}
                {!access.write && " You can read it. Your role does not allow you to change it."}
            </span>
            {owned && (
                <span className="flex flex-wrap gap-2">
                    {offered && <Button small onClick={onConsent}>Edit on this instance</Button>}
                    <ConfigurationLink instance={instance} path={path} />
                </span>
            )}
        </div>
    );
}

interface ConflictProps {
    readonly theirs: FileVersion | undefined;
    readonly onKeep: () => void;
    readonly onDiscard: () => void;
}

function ConflictNotice({theirs, onKeep, onDiscard}: ConflictProps): ReactElement {
    const container = useRef<HTMLDivElement>(null);

    // The button that found the conflict is gone, so the explanation takes over its focus.
    useEffect(() => container.current?.focus(), []);

    if (theirs === undefined) {
        return (
            <div ref={container} role="alert" tabIndex={-1} className="outline-none">
                <SessionNotice
                    tone="warning"
                    title="Somebody deleted this file while you were editing it"
                    action={<Button small onClick={onKeep}>Create it again</Button>}
                >
                    Nothing was saved, and your text is still here. You can create the file again with it.
                </SessionNotice>
            </div>
        );
    }

    return (
        <div ref={container} role="alert" tabIndex={-1} className="outline-none">
            <SessionNotice
                tone="warning"
                title="This file changed while you were editing it"
                action={(
                    <>
                        <Button small onClick={onDiscard}>Use the other version</Button>
                        <Button small tone="primary" onClick={onKeep}>Save this text</Button>
                    </>
                )}
            >
                Nothing was saved, and your text is still here. Below, it is compared with the version on the machine:
                removed lines exist only there, and added lines only in your text. Bring over what you want to keep,
                and then save.
            </SessionNotice>
        </div>
    );
}

interface DiscardProps {
    readonly title: string;
    readonly action: string;
    readonly busy?: boolean;
    readonly onConfirm: () => void;
    readonly onClose: () => void;
}

function DiscardDialog({title, action, busy = false, onConfirm, onClose}: DiscardProps): ReactElement {
    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action={action}
                tone="danger"
                busy={busy}
                error={null}
                onSubmit={onConfirm}
                onCancel={onClose}
                dismissal="Keep editing"
            >
                <p>The changes that you have not saved are lost.</p>
            </Form>
        </Dialog>
    );
}
