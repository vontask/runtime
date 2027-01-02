import {useInfiniteQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {discoveredFilesQuery, type LoopPlace} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {ScopeLink} from "@/features/fleet/scope-link";
import {useAddress} from "@/features/loop/address";
import {FilterBar} from "@/features/loop/list-filter";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Select} from "@/ui/field";
import type {IconName} from "@/ui/icon";
import {More} from "@/ui/ledger";
import {Divider, Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";
import {SelectionBar} from "@/ui/toolbar";

import {
    canPreview,
    explainAdoption,
    explainFile,
    FILE_STATES,
    FILE_VIEWS,
    listFileActions,
    readFileView,
    type FileAction,
    type FileView,
    type FoundFile,
} from "./file-text";
import {ImportDialog} from "./import-dialog";
import {PreviewDialog} from "./preview-dialog";
import {ReviewDialog} from "./review-dialog";

const VIEWS = (Object.keys(FILE_VIEWS) as FileView[]).map(value => ({value, label: FILE_VIEWS[value].label}));

const BUTTONS: Readonly<Record<FileAction, {readonly label: string; readonly icon: IconName}>> = {
    import: {label: "Import", icon: "add"},
    dismiss: {label: "Dismiss", icon: "exclusion"},
    return: {label: "Return to undecided", icon: "revert"},
};

interface Task {
    readonly files: readonly FoundFile[];
    readonly action: FileAction;
}

interface ListProps {
    readonly place: LoopPlace;
    /** Offers a filter by group and application. */
    readonly general?: boolean;
    /** Leaves out where a file was found, on a page that already says so. */
    readonly hidden?: readonly ("application" | "instance")[];
}

/** Files on running instances that no release owns. */
export function FileList({place, general = false, hidden = []}: ListProps): ReactElement {
    const {id, slug, can, findEnvironment} = useWorkspace();
    const navigate = useNavigate();
    const [{state, search, scope}, updateAddress] = useAddress();
    const [marked, setMarkedIds] = useState<ReadonlySet<string>>(new Set());
    const [task, setFileTask] = useState<Task>();
    const [shown, setShownFile] = useState<FoundFile>();
    const view: FileView = readFileView(state);
    const {states, adoption, empty} = FILE_VIEWS[view];

    const query = useInfiniteQuery(discoveredFilesQuery(id, {
        ...place,
        path: search,
        state: states,
        adoption,
    }));

    const files: readonly FoundFile[] = query.data?.pages.flatMap(page => page.items) ?? [];
    const choices: readonly FoundFile[] = files.filter(file => listFileActions(file, can).length > 0);
    const chosen: readonly FoundFile[] = choices.filter(file => marked.has(file.id));
    const limited: boolean = search !== undefined || (general && scope !== undefined);

    const actions: readonly FileAction[] = (Object.keys(BUTTONS) as FileAction[])
        .filter(action => chosen.some(file => listFileActions(file, can).includes(action)));

    const columns: readonly Column<FoundFile>[] = [
        {
            key: "file",
            label: "File",
            render: file => <FileName file={file} hidden={hidden} onOpen={() => setShownFile(file)} />,
        },
        {key: "state", label: "State", render: file => <FileState file={file} brief={view === "candidate"} />},
        ...(hidden.includes("application") ? [] : [{
            key: "application",
            label: "Application",
            render: ({applicationId, environmentId}: FoundFile) => (
                <>
                    <span className="pointer-coarse:[&_a]:inline-block pointer-coarse:[&_a]:py-1">
                        <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                    </span>
                    <span className="block text-note text-ink-mute">{findEnvironment(environmentId)?.name}</span>
                </>
            ),
        }]),
        {key: "changed", label: "Changed", render: ({modifiedAt}) => <Moment at={modifiedAt} />},
    ];

    function choose(action: FileAction): void {
        setFileTask({files: chosen.filter(file => listFileActions(file, can).includes(action)), action});
    }

    return (
        <>
            <FilterBar general={general}>
                <Select
                    aria-label="Files to show"
                    className="sm:max-w-48"
                    value={view}
                    onChange={event => updateAddress({
                        state: event.target.value === "candidate" ? undefined : event.target.value,
                    })}
                >
                    {VIEWS.map(({value, label}) => <option key={value} value={value}>{label}</option>)}
                </Select>
            </FilterBar>
            {query.error !== null && (
                <Failure error={query.error} subject="files outside the configuration" retry={query.refetch} />
            )}
            {query.isPending && <Pending rows={6} />}
            {query.isSuccess && files.length === 0 && (
                <p className="max-w-2xl py-2 text-ink-mute">
                    {limited ? "No file matches these filters." : empty}
                    {!limited && view !== "dismissed" && view !== "held" && (
                        " Runtime only searches where a live change policy has rules for it."
                    )}
                </p>
            )}
            <SelectionBar count={chosen.length} noun="file" onClear={() => setMarkedIds(new Set())}>
                {actions.map(action => (
                    <Button key={action} small icon={BUTTONS[action].icon} onClick={() => choose(action)}>
                        {BUTTONS[action].label}
                    </Button>
                ))}
            </SelectionBar>
            {files.length > 0 && (
                <DataTable
                    label="Files outside the configuration"
                    rows={files}
                    columns={columns}
                    identify={file => file.id}
                    describe={({path, instanceName}) => `${path} on ${instanceName}`}
                    {...(choices.length > 0 ? {selected: marked, onSelect: setMarkedIds} : {})}
                    menu={file => (
                        <>
                            <Item onSelect={() => setShownFile(file)}>Show the file</Item>
                            {listFileActions(file, can).map(action => (
                                <Item
                                    key={action}
                                    icon={BUTTONS[action].icon}
                                    onSelect={() => setFileTask({files: [file], action})}
                                >
                                    {BUTTONS[action].label}
                                </Item>
                            ))}
                            <Divider />
                            <Item
                                onSelect={() => void navigate({
                                    to: "/$workspace/instances/$instanceId",
                                    params: {workspace: slug, instanceId: file.instanceId},
                                })}
                            >
                                Open {file.instanceName}
                            </Item>
                        </>
                    )}
                />
            )}
            <More query={query} />
            {shown !== undefined && (
                <PreviewDialog
                    file={shown}
                    readable={canPreview(shown, can)}
                    actions={listFileActions(shown, can)}
                    onAct={action => {
                        setShownFile(undefined);
                        setFileTask({files: [shown], action});
                    }}
                    onClose={() => setShownFile(undefined)}
                />
            )}
            {task?.action === "import" && (
                <ImportDialog
                    files={task.files}
                    onDone={() => setMarkedIds(new Set())}
                    onClose={() => setFileTask(undefined)}
                />
            )}
            {task !== undefined && task.action !== "import" && (
                <ReviewDialog
                    files={task.files}
                    dismissed={task.action === "dismiss"}
                    onDone={() => setMarkedIds(new Set())}
                    onClose={() => setFileTask(undefined)}
                />
            )}
        </>
    );
}

interface NameProps {
    readonly file: FoundFile;
    readonly hidden: readonly string[];
    readonly onOpen: () => void;
}

function FileName({file, hidden, onOpen}: NameProps): ReactElement {
    const {path, size, instanceName, instances} = file;

    return (
        <>
            <button
                type="button"
                onClick={onOpen}
                className="min-h-6 text-left font-semibold break-all decoration-edge underline-offset-3 hover:underline"
            >
                {path}
            </button>
            <span className="block text-note text-ink-mute">
                {formatBytes(size)}
                {!hidden.includes("instance") && <> on {instanceName}</>}
                {instances > 1 && `, the same on ${instances} instances`}
            </span>
        </>
    );
}

interface StateProps {
    readonly file: FoundFile;
    /** Leaves out the state where every file of the list shares it, and says only what sets this one apart. */
    readonly brief: boolean;
}

function FileState({file, brief}: StateProps): ReactElement {
    const {slug} = useWorkspace();
    const {state, draftId} = file;
    const {label, tone} = FILE_STATES[state];
    const note: string | undefined = explainAdoption(file) ?? (state === "candidate" ? explainFile(file) : undefined);

    return (
        <>
            {(!brief || note === undefined) && <Status tone={tone}>{label}</Status>}
            {note !== undefined && <span className="block max-w-lg text-note text-ink-soft">{note}</span>}
            {draftId !== undefined && (
                <Link
                    to="/$workspace/drafts/$draftId"
                    params={{workspace: slug, draftId}}
                    className="block text-note underline decoration-edge underline-offset-3"
                >
                    Open the draft
                </Link>
            )}
        </>
    );
}
