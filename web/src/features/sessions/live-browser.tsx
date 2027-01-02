import {useQuery, useQueryClient} from "@tanstack/react-query";
import {useNavigate, useSearch} from "@tanstack/react-router";
import {useCallback, useRef, useState} from "react";
import type {DragEvent, ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {listingQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {FileCrumbs, listSteps} from "@/features/files/file-crumbs";
import {FileFrame, TreeFilter, useTreePanel} from "@/features/files/file-frame";
import {useKeep, useMarked} from "@/features/files/file-keep";
import {pickIcon} from "@/features/files/file-icon";
import {useFolders, useMode} from "@/features/files/file-mode";
import type {FileNode} from "@/features/files/file-nodes";
import {FileOverview, useRecent, type OverviewEntry} from "@/features/files/file-overview";
import {FileTree, type NodeLook} from "@/features/files/file-tree";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Divider, Item, Menu} from "@/ui/menu";
import {Pending} from "@/ui/notice";
import {SearchField} from "@/ui/toolbar";

import {FileItems, useFileActions} from "./file-actions";
import {CreateDialog, FetchDialog, type FilePlace} from "./file-dialogs";
import type {StartDownload} from "./file-download";
import {FilePage, nameLive} from "./file-editor";
import {FileList} from "./file-list";
import {containsPath, joinPath, splitPath} from "./file-path";
import {FileSearch} from "./file-search";
import type {UploadQueue} from "./file-upload";
import {useLiveTree, type Entry, type LiveTree} from "./live-tree";
import {ProtectedPaths, useProtection} from "./protected-paths";
import type {SessionAccess} from "./session-access";
import {SessionRefusal} from "./session-notice";

interface BrowserProps {
    readonly instance: Schema<"Instance">;
    readonly access: SessionAccess;
    readonly lead: ReactNode;
    readonly queue: UploadQueue;
    readonly download: StartDownload;
    /** Shows the configuration instead, with a file open if its path is given. Undefined if nobody may read it here. */
    readonly onConfigure: ((path: string) => void) | undefined;
}

interface Creation {
    readonly kind: "file" | "folder" | "fetch";
    readonly folder: string;
}

/** The files that one instance has on its machine, in a tree or one folder at a time. */
export function LiveBrowser(props: BrowserProps): ReactElement {
    const {instance, access, lead, queue, download, onConfigure} = props;
    const {id} = useWorkspace();
    const {path: folder = "", file, volume} = useSearch({strict: false});
    const navigate = useNavigate();
    const client = useQueryClient();
    const marked: ReadonlySet<string> = useMarked(useKeep());
    const panel = useTreePanel();
    const [mode] = useMode();
    const [filter, setFilterText] = useState("");
    const [creation, setNextCreation] = useState<Creation>();
    /** The folder that is searched. The results stay while one of them is open. */
    const [searched, setSearchFolder] = useState<string>();
    /** Grows with every change, so that a selection ends with what was done to it. */
    const [round, setChangeRound] = useState(0);
    const [protecting, setShieldsOpen] = useState(false);
    const shielded: boolean = useProtection(instance);
    const chooser = useRef<HTMLInputElement>(null);
    const target = useRef(folder);
    const actions = useFileActions(() => setChangeRound(round + 1));
    const open: string | undefined = file === undefined ? undefined : joinPath(folder, file);
    /** Takes the place of the list, in the folder that is searched. Another folder is listed as usual. */
    const searching: boolean = searched === folder;

    const memory: string = volume === undefined ? instance.applicationId : `${instance.applicationId}.${volume}`;
    const {opened, toggle, collapse} = useFolders(memory, open);
    const recent: readonly string[] = useRecent(memory, open);

    const tree: LiveTree = useLiveTree({
        instanceId: instance.id,
        volume,
        opened,
        filter,
        enabled: mode === "tree",
    });

    const unsaved = useCallback((path: string): boolean => marked.has(nameLive(volume, path)), [marked, volume]);
    const configure = volume === undefined ? onConfigure : undefined;

    function locate(inside: string): FilePlace {
        return {instance, access, folder: inside, volume, download};
    }

    function openFile(path: string): void {
        const {folder: parent, name} = splitPath(path);

        panel.setDrawn(false);

        void navigate({
            to: ".",
            search: previous => ({...previous, path: parent === "" ? undefined : parent, file: name}),
        });
    }

    function openFolder(path: string): void {
        panel.setDrawn(false);

        void navigate({
            to: ".",
            search: previous => ({...previous, path: path === "" ? undefined : path, file: undefined}),
        });
    }

    function search(inside: string): void {
        setSearchFolder(inside);

        openFolder(inside);
    }

    async function upload(files: readonly File[], inside: string): Promise<void> {
        const query = listingQuery(id, instance.id, {path: inside, volume});

        // Without the listing the agent still refuses to replace what it finds.
        const listing = await client.ensureQueryData(query).catch(() => undefined);
        const entries = new Map((listing?.entries ?? []).map(entry => [entry.name, entry]));

        queue.add({path: inside, volume}, files, entries);
    }

    function choose(inside: string): void {
        target.current = inside;

        chooser.current?.click();
    }

    function drawEntry(entry: Entry, inside: string, listed: boolean): ReactElement {
        const path: string = joinPath(inside, entry.name);
        const show = entry.kind === "folder" ? openFolder : openFile;

        return (
            <>
                <FileItems
                    place={locate(inside)}
                    entry={entry}
                    onAct={action => actions.begin(action, [entry], locate(inside))}
                    onOpen={() => show(path)}
                    onConfigure={configure === undefined || entry.kind !== "file" ? undefined : () => configure(path)}
                />
                {entry.kind === "folder" && !listed && access.write && (
                    <>
                        <Divider />
                        {drawAdditions(path)}
                    </>
                )}
            </>
        );
    }

    function drawAdditions(inside: string): ReactElement {
        return (
            <>
                <Item icon="transfer" onSelect={() => choose(inside)}>Upload files</Item>
                <Item icon="file" onSelect={() => setNextCreation({kind: "file", folder: inside})}>New file</Item>
                <Item icon="folder" onSelect={() => setNextCreation({kind: "folder", folder: inside})}>New folder</Item>
                <Item icon="download" onSelect={() => setNextCreation({kind: "fetch", folder: inside})}>
                    Fetch from URL
                </Item>
            </>
        );
    }

    function drawMenu(node: FileNode<Entry> | undefined): ReactNode {
        if (node?.value !== undefined) {
            return drawEntry(node.value, splitPath(node.path).folder, false);
        }

        return (
            <>
                <Item icon="folder-open" onSelect={() => openFolder("")}>Show all files</Item>
                <Item icon="search" onSelect={() => search("")}>Search files</Item>
                <Item
                    icon="download"
                    onSelect={() => download({path: ".", volume, archive: true})}
                >
                    Download as .tar.gz
                </Item>
                {opened.size > 0 && <Item icon="up" onSelect={collapse}>Close all folders</Item>}
                {access.write && (
                    <>
                        <Divider />
                        {drawAdditions("")}
                    </>
                )}
            </>
        );
    }

    function look({name, path, kind, value}: FileNode<Entry>, unfolded: boolean): NodeLook {
        const foreign: boolean = volume === undefined && value?.managed === false;

        const edited: boolean = volume === undefined
            && kind === "folder"
            && containsPath(path, instance.observed.drifted);

        const marks: readonly (string | undefined)[] = value === undefined
            ? []
            : [
                volume === undefined ? describeSource(value) : undefined,
                edited ? "Contains files that were edited on the machine" : undefined,
                value.drifted && !edited ? "Edited on the machine" : undefined,
                value.protected === true ? "Protected" : undefined,
                value.rendered ? "May contain secrets" : undefined,
                kind === "link" ? "Link, which cannot be opened here" : undefined,
            ];

        return {
            icon: pickIcon(name, kind, unfolded),
            // What the application wrote by itself steps back behind what somebody decided.
            label: <span className={foreign ? "text-ink-soft" : ""}>{name}</span>,
            title: marks.filter(Boolean).join(". "),
            marks: (
                <span className="flex items-center gap-1.5 text-note text-ink-mute">
                    {(value?.rendered === true || value?.protected === true) && <Icon name="lock" size={12} />}
                    {unsaved(path) && <span className="text-warn">Unsaved</span>}
                    {(edited || (value?.drifted === true && kind === "file")) && (
                        <span className="text-warn">Edited</span>
                    )}
                </span>
            ),
        };
    }

    function drawOverview(): ReactElement {
        const owner: string = nameLive(volume, "");

        function write(path: string): OverviewEntry {
            const {folder: parent, name} = splitPath(path);

            return {
                key: path,
                icon: pickIcon(name, "file"),
                label: path,
                search: {path: parent === "" ? undefined : parent, file: name},
            };
        }

        return (
            <FileOverview
                summary={(
                    <>
                        These are the files on the machine of {instance.name}. Choose one in the tree to open it.
                        {volume === undefined && " Names in grey are not part of the configuration, so deployments "
                            + "leave them alone."}
                    </>
                )}
                groups={[
                    {
                        title: "Not saved",
                        note: "Kept only while this page is open.",
                        entries: [...marked]
                            .filter(name => name.startsWith(owner))
                            .map(name => write(name.slice(owner.length))),
                    },
                    {
                        title: "Edited on the machine",
                        note: "These files no longer match the configuration that was deployed.",
                        entries: volume === undefined ? instance.observed.drifted.map(write) : [],
                    },
                    {
                        title: "Opened recently",
                        // The configuration shares the list, and what is not a file there begins with a slash.
                        entries: recent.filter(path => !path.startsWith("/")).map(write),
                    },
                ]}
            />
        );
    }

    const note: string = volume === undefined
        ? `Changes take effect at once, on ${instance.name} only.`
        : "A volume holds the application’s own data. No deployment changes it, and it outlives the instance.";

    return (
        <FileFrame
            lead={lead}
            note={access.write ? note : "You can read these files. Your role does not allow you to change them."}
            brief={file !== undefined}
            actions={shielded
                ? [{label: "Protected paths", icon: "lock", onSelect: () => setShieldsOpen(true)}]
                : []}
            panel={panel}
            tree={(
                <>
                    <TreeFilter
                        value={filter}
                        onChange={setFilterText}
                        actions={access.write && (
                            <Menu trigger={<Button small tone="quiet" icon="add" aria-label="Add a file" />}>
                                {drawAdditions("")}
                            </Menu>
                        )}
                    />
                    {tree.error === null && tree.read("") === undefined && (
                        <div className="p-3"><Pending rows={6} label="Loading the files" /></div>
                    )}
                    {tree.error !== null && (
                        <div className="p-3 text-ink-soft">
                            The files could not be read.{" "}
                            <Button small onClick={() => void tree.retry()}>Try again</Button>
                        </div>
                    )}
                    <FileTree
                        label="Files"
                        read={tree.read}
                        opened={tree.opened}
                        selected={open}
                        draw={look}
                        menu={drawMenu}
                        onToggle={toggle}
                        onOpen={({path, kind}) => kind === "file" && openFile(path)}
                    />
                    {filter.trim() !== "" && (
                        <div className="border-t border-rule px-3 py-2 text-note text-ink-mute">
                            <p>Only folders that were opened are filtered.</p>
                            <Button small className="mt-1.5" onClick={() => search("")}>Search all files</Button>
                        </div>
                    )}
                </>
            )}
        >
            {access.write && (
                <input
                    ref={chooser}
                    type="file"
                    multiple
                    hidden
                    aria-label="Choose files to upload"
                    onChange={event => {
                        void upload([...event.target.files ?? []], target.current);

                        // The same file can then be chosen again.
                        event.target.value = "";
                    }}
                />
            )}
            {open !== undefined && file !== undefined && (
                <FilePage
                    key={`${volume ?? ""}:${open}`}
                    place={locate(folder)}
                    name={file}
                    actions={actions}
                    onConfigure={configure === undefined ? undefined : () => configure(open)}
                />
            )}
            <div hidden={file !== undefined} className="min-h-0 flex-1 overflow-y-auto px-4 pb-6">
                {file === undefined && (
                    <FolderPage
                        key={`${volume ?? ""}:${folder}:${round}`}
                        place={locate(folder)}
                        filtered={mode === "explorer"}
                        overview={mode === "tree" && panel.open && folder === "" ? drawOverview() : undefined}
                        searching={searching}
                        additions={access.write && drawAdditions(folder)}
                        unsaved={unsaved}
                        menu={entry => drawEntry(entry, folder, true)}
                        onAct={(action, entries) => actions.begin(action, entries, locate(folder))}
                        onSearch={() => setSearchFolder(searching ? undefined : folder)}
                        onUpload={files => void upload(files, folder)}
                    />
                )}
                {searched !== undefined && (
                    <div hidden={!searching} className="pt-2">
                        <FileSearch
                            key={searched}
                            place={locate(searched)}
                            onClose={() => setSearchFolder(undefined)}
                        />
                    </div>
                )}
            </div>
            {actions.dialog}
            {protecting && <ProtectedPaths instance={instance} onClose={() => setShieldsOpen(false)} />}
            {creation?.kind === "fetch" && (
                <FetchDialog place={locate(creation.folder)} onClose={() => setNextCreation(undefined)} />
            )}
            {creation !== undefined && creation.kind !== "fetch" && (
                <CreateDialog
                    place={locate(creation.folder)}
                    kind={creation.kind}
                    onCreated={path => creation.kind === "file" && openFile(path)}
                    onClose={() => setNextCreation(undefined)}
                />
            )}
        </FileFrame>
    );
}

/** Says what the colour of a name in the tree means. */
function describeSource({managed, kind}: Entry): string {
    if (!managed) {
        return "Not part of the configuration";
    }

    return kind === "folder" ? "Contains files from the configuration" : "From the configuration";
}

interface FolderProps {
    readonly place: FilePlace;
    /** Offers a filter here, where no tree has one. */
    readonly filtered: boolean;
    /** Replaces the list in a wide window, where a tree beside it lists the same entries. */
    readonly overview: ReactNode;
    /** Whether a search is shown instead of the list. */
    readonly searching: boolean;
    readonly additions: ReactNode;
    readonly unsaved: (path: string) => boolean;
    readonly menu: (entry: Entry) => ReactNode;
    readonly onAct: Parameters<typeof FileList>[0]["onAct"];
    readonly onSearch: () => void;
    readonly onUpload: (files: readonly File[]) => void;
}

function FolderPage(props: FolderProps): ReactElement {
    const {place, filtered, overview, searching, additions, unsaved, menu, onAct, onSearch, onUpload} = props;
    const {instance, access, folder, volume, download} = place;
    const {id} = useWorkspace();
    const [filter, setFilterText] = useState("");
    const [hovered, setDropHovered] = useState(false);
    const query = useQuery(listingQuery(id, instance.id, {path: folder, volume}));
    const listed: boolean = !searching && query.error === null;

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

            onUpload([...event.dataTransfer.files]);
        }
    }

    return (
        <div
            onDragOver={hover}
            onDragLeave={() => setDropHovered(false)}
            onDrop={drop}
            className={[
                searching ? "" : "min-h-full",
                hovered ? "rounded-sm outline-2 -outline-offset-2 outline-here" : "",
            ].join(" ")}
        >
            <div className="sticky top-0 z-10 flex min-h-11 flex-wrap items-center gap-2 bg-sheet py-1.5">
                <FileCrumbs
                    folder
                    steps={listSteps(volume ?? "All files", folder)}
                    name={folder === "" ? volume ?? "All files" : splitPath(folder).name}
                    place={folder}
                />
                <span className="ml-auto flex flex-wrap items-center gap-2">
                    {filtered && !searching && (
                        <SearchField
                            label="Filter by name"
                            placeholder="Filter by name"
                            value={filter}
                            className="w-44"
                            onChange={setFilterText}
                        />
                    )}
                    <Button small tone="quiet" icon="search" aria-expanded={searching} onClick={onSearch}>
                        Search files
                    </Button>
                    <Button
                        small
                        tone="quiet"
                        icon="restart"
                        aria-label="Refresh"
                        title="Refresh"
                        busy={query.isFetching && query.data !== undefined}
                        onClick={() => void query.refetch()}
                    />
                    <Button
                        small
                        tone="quiet"
                        icon="download"
                        aria-label="Download folder"
                        title="Download this folder as .tar.gz"
                        onClick={() => download({path: folder === "" ? "." : folder, volume, archive: true})}
                    />
                    {additions !== false && <Menu trigger={<Button small icon="add">Add</Button>}>{additions}</Menu>}
                </span>
            </div>
            {!searching && query.error !== null && <SessionRefusal error={query.error} retry={query.refetch} />}
            {listed && query.data === undefined && <Pending rows={6} label="Loading the folder" />}
            {listed && overview !== undefined && <div className="max-md:hidden">{overview}</div>}
            {listed && query.data !== undefined && (
                <div className={overview === undefined ? "" : "md:hidden"}>
                    <FileList
                        place={place}
                        entries={query.data.entries}
                        truncated={query.data.truncated}
                        filter={filter}
                        unsaved={unsaved}
                        menu={menu}
                        onAct={onAct}
                    />
                </div>
            )}
        </div>
    );
}
