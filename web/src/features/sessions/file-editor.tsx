import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useBlocker} from "@tanstack/react-router";
import {useEffect, useRef, useState} from "react";
import type {KeyboardEvent, ReactElement, ReactNode} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {listingQuery, textQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button, buttonClass} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Dialog, Form} from "@/ui/dialog";
import {Icon} from "@/ui/icon";
import {Pending} from "@/ui/notice";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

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
    showLines,
    TEXT_LIMIT,
    type FileDraft,
    type FileVersion,
    type LineEnding,
} from "./file-draft";
import {buildAddress, joinPath} from "./file-path";
import {ManagedNotice} from "./managed-notice";
import {SessionNotice, SessionRefusal} from "./session-notice";

type Entry = Schema<"FileEntry">;

interface PageProps {
    readonly place: FilePlace;
    readonly name: string;
}

/** Opens one file. Nothing that may hold secrets is requested before the reader asks for it. */
export function FilePage({place, name}: PageProps): ReactElement {
    const {instance, access, folder, volume} = place;
    const {id} = useWorkspace();
    const [revealed, setContentRevealed] = useState(false);
    const listing = useQuery(listingQuery(id, instance.id, {path: folder, volume}));
    const path: string = joinPath(folder, name);
    const entry: Entry | undefined = listing.data?.entries.find(item => item.name === name);
    const secret: boolean = entry?.rendered === true;
    const readable: boolean = listing.data !== undefined && (!secret || (access.reveal && revealed));
    const text = useQuery({...textQuery(id, instance.id, {path, volume}), enabled: readable});

    const download: ReactElement = (
        <a href={buildAddress(id, instance.id, {path, volume})} download={name} className={buttonClass()}>
            <Icon name="download" />
            Download
        </a>
    );

    if (listing.error !== null) {
        return <SessionRefusal error={listing.error} retry={listing.refetch} />;
    }

    if (secret && !readable) {
        return (
            <div className="max-w-xl py-8">
                <p className="text-lead font-semibold">This file may contain secrets</p>
                <p className="mt-1 text-ink-soft">
                    Runtime wrote variables into it when it was deployed.
                    {access.reveal
                        ? " Opening it shows them on your screen, and the activity log records that you did."
                        : " Your role does not allow you to reveal secret values, so its content stays hidden."}
                </p>
                {access.reveal && (
                    <Button icon="reveal" className="mt-4" onClick={() => setContentRevealed(true)}>
                        Show the content
                    </Button>
                )}
            </div>
        );
    }

    if (text.error !== null && text.data === undefined) {
        return (
            <SessionRefusal
                error={text.error}
                retry={text.refetch}
                action={isCode(text.error, "file_not_text", "file_too_large") ? download : undefined}
            />
        );
    }

    if (text.data === undefined) {
        return <Pending rows={8} label="Loading the file" />;
    }

    return <FileEditor place={place} path={path} opened={text.data} download={download} />;
}

interface EditorProps {
    readonly place: FilePlace;
    readonly path: string;
    readonly opened: Schema<"FileText">;
    readonly download: ReactNode;
}

function FileEditor({place, path, opened, download}: EditorProps): ReactElement {
    const {instance, access, volume} = place;
    const {id} = useWorkspace();
    const {managed, drifted} = opened.entry;
    const [draft, setFileDraft] = useState<FileDraft>(() => openDraft(opened));
    /** Grows when the editor has to start again with another text. */
    const [edition, setEditorEdition] = useState(0);
    const [consented, setChangeConsent] = useState(false);
    const [owned, setFileOwned] = useState(managed);
    const [intent, setDialogIntent] = useState<"reload" | "discard">();
    const client = useQueryClient();
    const announce = useToast();
    const editor = useRef<HTMLDivElement>(null);

    const query = textQuery(id, instance.id, {path, volume});
    const ending: LineEnding = detectEnding(draft.base?.content ?? opened.content);
    const writable: boolean = access.write && (!owned || (access.configure && consented));
    const dirty: boolean = isDirty(draft);
    const size: number = dirty ? new TextEncoder().encode(draft.text).length : 0;
    const blocker = useBlocker({shouldBlockFn: () => dirty, enableBeforeUnload: () => dirty, withResolver: true});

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
        <div onKeyDown={handleKeys}>
            <div className="mb-3 flex flex-wrap items-center gap-2">
                <span role="status" className="mr-auto">
                    {rival === undefined && dirty && <Status tone="waiting">Unsaved changes</Status>}
                    {rival === undefined && !dirty && drifted && (
                        <Status tone="warning">Edited on the machine</Status>
                    )}
                </span>
                {download}
                {rival === undefined && (
                    <Button
                        icon="restart"
                        busy={reload.isPending}
                        onClick={() => dirty ? setDialogIntent("reload") : reload.mutate()}
                    >
                        Reload
                    </Button>
                )}
                {access.write && rival === undefined && (
                    <Button
                        tone="primary"
                        busy={save.isPending}
                        disabled={!writable || !dirty || size > TEXT_LIMIT}
                        onClick={submit}
                    >
                        Save
                    </Button>
                )}
            </div>
            <div className="grid grid-cols-[minmax(0,1fr)] gap-3">
                {owned && !consented && access.write && (
                    <ManagedNotice
                        instance={instance}
                        access={access}
                        path={path}
                        action={access.configure && (
                            <Button small onClick={() => setChangeConsent(true)}>Edit on this instance</Button>
                        )}
                    />
                )}
                {!access.write && (
                    <p className="text-note text-ink-mute">
                        You can read this file. Your role does not allow you to change it.
                    </p>
                )}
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
                <div ref={editor}>
                    <CodeView
                        key={`${edition}:${String(writable)}`}
                        label={`Content of ${path}`}
                        path={path}
                        exact={ending === "mixed"}
                        value={showLines(draft.text, ending)}
                        original={theirs === undefined ? undefined : showLines(theirs.content, ending)}
                        onChange={writable
                            ? text => setFileDraft(current => editDraft(current, restoreLines(text, ending)))
                            : undefined}
                    />
                </div>
                {ending === "mixed" && writable && (
                    <p className="text-note text-ink-mute">
                        This file mixes line endings. They are kept as they are, and each extra one is shown as a dot.
                    </p>
                )}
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
            {blocker.status === "blocked" && (
                <DiscardDialog
                    title="Leave without saving?"
                    action="Leave"
                    onConfirm={blocker.proceed}
                    onClose={blocker.reset}
                />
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
