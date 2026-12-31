import {keepPreviousData, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useBlocker, useNavigate, useSearch} from "@tanstack/react-router";
import {useEffect, useRef, useState, useSyncExternalStore} from "react";
import type {DragEvent, ReactElement} from "react";

import type {Schema} from "@/api/client";
import {listingQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Pending} from "@/ui/notice";

import {CreateDialog, type FilePlace} from "./file-dialogs";
import {FilePage} from "./file-editor";
import {FileList} from "./file-list";
import {joinPath, listCrumbs, splitPath} from "./file-path";
import {createQueue, isActive, type UploadQueue} from "./file-upload";
import type {SessionAccess} from "./session-access";
import {SessionRefusal} from "./session-notice";
import {UploadList} from "./upload-list";

interface ViewProps {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
}

export function FilesView({instance, access}: ViewProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {path: folder = "", file} = useSearch({strict: false});
    const client = useQueryClient();
    const navigate = useNavigate();
    const place: FilePlace = {instance, access, folder};

    const [queue] = useState<UploadQueue>(() => createQueue(id, instance.id, () => {
        void client.invalidateQueries({queryKey: ["live", id, instance.id, "listing"]});
    }));

    const uploads = useSyncExternalStore(queue.watch, queue.read);
    const active: boolean = uploads.some(isActive);

    useEffect(() => queue.stop, [queue]);

    // Moving between folders keeps the uploads. Leaving the files ends them.
    const blocker = useBlocker({
        shouldBlockFn: ({current, next}) => active && current.pathname !== next.pathname,
        enableBeforeUnload: () => active,
        withResolver: true,
    });

    function openFile(path: string): void {
        const parts = splitPath(path);

        void navigate({
            to: "/$workspace/instances/$instanceId/$view",
            params: {workspace: slug, instanceId: instance.id, view: "files"},
            search: previous => ({
                ...(previous.env === undefined ? {} : {env: previous.env}),
                ...(parts.folder === "" ? {} : {path: parts.folder}),
                file: parts.name,
            }),
        });
    }

    return (
        <>
            <FileCrumbs instanceId={instance.id} folder={folder} file={file} />
            <UploadList instance={instance} access={access} items={uploads} queue={queue} />
            {file === undefined
                ? <FolderPage key={folder} place={place} queue={queue} onOpen={openFile} />
                : <FilePage key={`${folder}/${file}`} place={place} name={file} />}
            {blocker.status === "blocked" && (
                <Dialog open title="Leave while files are uploading?" onClose={blocker.reset}>
                    <Form
                        action="Leave"
                        tone="danger"
                        busy={false}
                        error={null}
                        onSubmit={blocker.proceed}
                        onCancel={blocker.reset}
                        dismissal="Stay"
                    >
                        <p>Uploads that have not finished are cancelled. The files on the machine stay as they were.</p>
                    </Form>
                </Dialog>
            )}
        </>
    );
}

interface CrumbProps {
    readonly instanceId: string;
    readonly folder: string;
    readonly file: string | undefined;
}

function FileCrumbs({instanceId, folder, file}: CrumbProps): ReactElement {
    const {slug} = useWorkspace();
    const folders = [{name: "All files", path: ""}, ...listCrumbs(folder)];
    const heading = useRef<HTMLSpanElement>(null);
    const place: string = joinPath(folder, file ?? "");
    const shown = useRef(place);

    // The link that was followed is gone. Going back returns to the entry that was opened, and otherwise the new place
    // takes over the focus and is read out.
    useEffect(() => {
        const previous: string = shown.current;

        if (previous === place) {
            return;
        }

        const inside: string = place === "" ? "" : `${place.replace(/\/$/, "")}/`;
        const [child = ""] = previous.startsWith(inside) ? previous.slice(inside.length).split("/") : [];

        const link: HTMLElement | null = child === "" || file !== undefined
            ? null
            : document.querySelector(`[data-entry="${CSS.escape(child)}"]`);

        shown.current = place;

        (link ?? heading.current)?.focus();
    }, [place, file]);

    return (
        <nav aria-label="Folder" className="mb-3">
            <ol className="flex flex-wrap items-center gap-x-1.5 gap-y-1 font-mono text-code">
                {folders.map(({name, path}, index) => {
                    const last: boolean = file === undefined && index === folders.length - 1;

                    return (
                        <li key={path} className="flex items-center gap-1.5">
                            {index > 0 && <span aria-hidden="true" className="text-ink-mute">/</span>}
                            {last
                                ? (
                                    <span
                                        ref={heading}
                                        tabIndex={-1}
                                        aria-current="page"
                                        className="font-semibold break-all outline-none"
                                    >
                                        {name}
                                    </span>
                                )
                                : (
                                    <Link
                                        to="/$workspace/instances/$instanceId/$view"
                                        params={{workspace: slug, instanceId, view: "files"}}
                                        search={previous => ({env: previous.env, ...(path === "" ? {} : {path})})}
                                        className="break-all text-ink-soft decoration-edge underline-offset-3 hover:text-ink hover:underline pointer-coarse:py-1"
                                    >
                                        {name}
                                    </Link>
                                )}
                        </li>
                    );
                })}
                {file !== undefined && (
                    <li className="flex items-center gap-1.5">
                        <span aria-hidden="true" className="text-ink-mute">/</span>
                        <span
                            ref={heading}
                            tabIndex={-1}
                            aria-current="page"
                            className="font-semibold break-all outline-none"
                        >
                            {file}
                        </span>
                    </li>
                )}
            </ol>
        </nav>
    );
}

interface FolderProps {
    readonly place: FilePlace;
    readonly queue: UploadQueue;
    readonly onOpen: (path: string) => void;
}

function FolderPage({place, queue, onOpen}: FolderProps): ReactElement {
    const {instance, access, folder} = place;
    const {id} = useWorkspace();
    const [creating, setCreateKind] = useState<"file" | "folder">();
    const [hovered, setDropHovered] = useState(false);
    const chooser = useRef<HTMLInputElement>(null);
    const query = useQuery({...listingQuery(id, instance.id, folder), placeholderData: keepPreviousData});

    function upload(files: FileList | null): void {
        const entries = new Map((query.data?.entries ?? []).map(entry => [entry.name, entry]));

        queue.add(folder, [...files ?? []], entries);
    }

    function hover(event: DragEvent): void {
        if (access.write && event.dataTransfer.types.includes("Files")) {
            event.preventDefault();

            setDropHovered(true);
        }
    }

    function drop(event: DragEvent): void {
        setDropHovered(false);

        if (access.write && event.dataTransfer.types.includes("Files")) {
            event.preventDefault();

            upload(event.dataTransfer.files);
        }
    }

    if (query.error !== null) {
        return <SessionRefusal error={query.error} retry={query.refetch} />;
    }

    return (
        <div
            onDragOver={hover}
            onDragLeave={() => setDropHovered(false)}
            onDrop={drop}
            className={hovered ? "rounded-sm outline-2 outline-offset-8 outline-here" : ""}
        >
            <div className="mb-3 flex flex-wrap items-center gap-2">
                {access.write && (
                    <>
                        <Button tone="primary" icon="deployment" onClick={() => chooser.current?.click()}>
                            Upload
                        </Button>
                        <Button icon="add" onClick={() => setCreateKind("file")}>New file</Button>
                        <Button icon="group" onClick={() => setCreateKind("folder")}>New folder</Button>
                        <input
                            ref={chooser}
                            type="file"
                            multiple
                            hidden
                            aria-label="Choose files to upload"
                            onChange={event => {
                                upload(event.target.files);

                                // The same file can then be chosen again.
                                event.target.value = "";
                            }}
                        />
                    </>
                )}
                <Button
                    tone="quiet"
                    icon="restart"
                    busy={query.isFetching && query.data !== undefined}
                    onClick={() => void query.refetch()}
                >
                    Refresh
                </Button>
                {!access.write && (
                    <span className="text-note text-ink-mute">
                        You can read these files. Your role does not allow you to change them.
                    </span>
                )}
            </div>
            {query.data === undefined
                ? <Pending rows={6} label="Loading the folder" />
                : <FileList place={place} listing={query.data} />}
            {creating !== undefined && (
                <CreateDialog
                    place={place}
                    kind={creating}
                    onCreated={path => creating === "file" && onOpen(path)}
                    onClose={() => setCreateKind(undefined)}
                />
            )}
        </div>
    );
}
