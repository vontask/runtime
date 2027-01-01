import {useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useBlocker, useNavigate, useSearch} from "@tanstack/react-router";
import {useEffect, useRef, useState, useSyncExternalStore} from "react";
import type {DragEvent, ReactElement} from "react";

import type {Schema} from "@/api/client";
import {listingQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Icon} from "@/ui/icon";
import {Pending} from "@/ui/notice";

import {CreateDialog, FetchDialog, type FilePlace} from "./file-dialogs";
import {DownloadList, useDownloads} from "./file-download";
import {FilePage} from "./file-editor";
import {FileList} from "./file-list";
import {joinPath, listCrumbs, splitPath, writeSearch} from "./file-path";
import {FileSearch} from "./file-search";
import {JobList} from "./job-list";
import {createQueue, isActive, type UploadQueue} from "./file-upload";
import {ProtectedPaths} from "./protected-paths";
import {useTerms, type SessionAccess, type SessionProvider} from "./session-access";
import {SessionRefusal} from "./session-notice";
import {UploadList} from "./upload-list";

interface ViewProps {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
    readonly provider: SessionProvider | undefined;
}

export function FilesView({instance, access, provider}: ViewProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {path: folder = "", file, volume} = useSearch({strict: false});
    const {workload} = useTerms(instance);
    const client = useQueryClient();
    const navigate = useNavigate();
    const downloads = useDownloads(instance.id);
    const place: FilePlace = {instance, access, folder, volume, download: downloads.start};
    const offered: boolean = provider?.capabilities.has("volumes.files") === true;
    const volumes: readonly string[] = offered ? (workload?.volumes ?? []).map(({name}) => name) : [];

    const [queue] = useState<UploadQueue>(() => createQueue(id, instance.id, () => {
        void client.invalidateQueries({queryKey: ["live", id, instance.id, "listing"]});
    }));

    const uploads = useSyncExternalStore(queue.watch, queue.read);
    const active: boolean = uploads.some(isActive);

    useEffect(() => queue.stop, [queue]);

    // Moving between folders keeps the uploads. Leaving the files stops them.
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
                ...writeSearch({path: parts.folder, volume}, parts.name),
            }),
        });
    }

    return (
        <>
            <ProtectedPaths instance={instance} />
            <PlaceLinks instanceId={instance.id} volumes={volumes} current={volume} />
            <FileCrumbs key={volume ?? ""} instanceId={instance.id} folder={folder} file={file} volume={volume} />
            <UploadList instance={instance} access={access} items={uploads} queue={queue} />
            <JobList instanceId={instance.id} access={access} />
            <DownloadList instanceId={instance.id} downloads={downloads} />
            {file === undefined
                ? <FolderPage key={`${volume ?? ""}:${folder}`} place={place} queue={queue} onOpen={openFile} />
                : <FilePage key={`${volume ?? ""}:${folder}/${file}`} place={place} name={file} />}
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
                        <p>
                            Uploads that have not finished stop. To continue one from where it stopped, choose the same
                            file again.
                        </p>
                    </Form>
                </Dialog>
            )}
        </>
    );
}

interface LinksProps {
    readonly instanceId: string;
    readonly volumes: readonly string[];
    readonly current: string | undefined;
}

/** Leads to the live directory and to each volume, which are separate directories on the machine. */
function PlaceLinks({instanceId, volumes, current}: LinksProps): ReactElement | null {
    const {slug} = useWorkspace();
    const places: readonly (string | undefined)[] = [...new Set([undefined, ...volumes, current])];

    if (places.length === 1) {
        return null;
    }

    return (
        <div className="mb-4 grid gap-2 border-b border-rule pb-4">
            <nav aria-label="Directory">
                <ul className="flex flex-wrap gap-1.5">
                    {places.map(volume => (
                        <li key={volume ?? ""} className="min-w-0">
                            <Link
                                to="/$workspace/instances/$instanceId/$view"
                                params={{workspace: slug, instanceId, view: "files"}}
                                search={previous => ({env: previous.env, ...writeSearch({path: "", volume})})}
                                aria-current={volume === current ? "true" : undefined}
                                className={`flex min-h-8 items-center gap-2 rounded-sm px-2.5 inset-ring pointer-coarse:min-h-11 ${volume === current ? "bg-here-wash font-medium inset-ring-here" : "text-ink-soft inset-ring-rule hover:bg-hover hover:text-ink"}`}
                            >
                                <Icon name={volume === undefined ? "file" : "archive"} />
                                <span className="break-all">{volume ?? "Live directory"}</span>
                            </Link>
                        </li>
                    ))}
                </ul>
            </nav>
            <p className="max-w-3xl text-note text-ink-mute">
                {current === undefined
                    ? "The files of the release and everything that the application writes beside them."
                    : "A volume holds the application's own data. No release changes it, and it outlives the instance."}
            </p>
        </div>
    );
}

interface CrumbProps {
    readonly instanceId: string;
    readonly volume: string | undefined;
    readonly folder: string;
    readonly file: string | undefined;
}

function FileCrumbs({instanceId, volume, folder, file}: CrumbProps): ReactElement {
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
                                        search={previous => ({env: previous.env, ...writeSearch({path, volume})})}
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
    const {instance, access, folder, volume, download} = place;
    const {id} = useWorkspace();
    const [creating, setCreateKind] = useState<"file" | "folder">();
    const [fetching, setFetching] = useState(false);
    const [searching, setSearching] = useState(false);
    const [hovered, setDropHovered] = useState(false);
    const chooser = useRef<HTMLInputElement>(null);
    const query = useQuery(listingQuery(id, instance.id, {path: folder, volume}));

    function upload(files: FileList | null): void {
        const entries = new Map((query.data?.entries ?? []).map(entry => [entry.name, entry]));

        queue.add({path: folder, volume}, [...files ?? []], entries);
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
                        <Button icon="download" onClick={() => setFetching(true)}>Fetch from URL</Button>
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
                    icon="download"
                    onClick={() => download({path: folder === "" ? "." : folder, volume, archive: true})}
                >
                    Download folder
                </Button>
                <Button
                    tone="quiet"
                    icon="search"
                    aria-expanded={searching}
                    onClick={() => setSearching(!searching)}
                >
                    Search files
                </Button>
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
            {searching && <FileSearch place={place} />}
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
            {fetching && <FetchDialog place={place} onClose={() => setFetching(false)} />}
        </div>
    );
}
