import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {discoveredFilesQuery, type LoopPlace} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {useAddress} from "@/features/loop/address";
import {FilterBar} from "@/features/loop/list-filter";
import {Button} from "@/ui/button";
import {Checkbox, Choice} from "@/ui/field";
import type {IconName} from "@/ui/icon";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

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
    const {id, can} = useWorkspace();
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

    function mark(fileId: string, checked: boolean): void {
        const next = new Set(marked);

        if (checked) {
            next.add(fileId);
        } else {
            next.delete(fileId);
        }

        setMarkedIds(next);
    }

    function choose(action: FileAction): void {
        setFileTask({files: chosen.filter(file => listFileActions(file, can).includes(action)), action});
    }

    return (
        <>
            <FilterBar general={general}>
                <Choice
                    label="Files to show"
                    value={view}
                    options={VIEWS}
                    onChange={value => updateAddress({state: value === "candidate" ? undefined : value})}
                />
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
            {choices.length > 0 && (
                <div className="mb-1 flex min-h-9 flex-wrap items-center gap-2">
                    <span role="status" className="text-ink-soft">
                        {chosen.length > 0 ? `${countNoun(chosen.length, "file")} chosen` : ""}
                    </span>
                    {actions.map(action => (
                        <Button key={action} small icon={BUTTONS[action].icon} onClick={() => choose(action)}>
                            {BUTTONS[action].label}
                        </Button>
                    ))}
                    {choices.length > 1 && chosen.length < choices.length && (
                        <Button
                            small
                            tone="quiet"
                            onClick={() => setMarkedIds(new Set(choices.map(file => file.id)))}
                        >
                            Choose all {choices.length} listed
                        </Button>
                    )}
                    {chosen.length > 0 && (
                        <Button small tone="quiet" onClick={() => setMarkedIds(new Set())}>Clear</Button>
                    )}
                </div>
            )}
            {files.length > 0 && (
                <Ledger
                    label="Files outside the configuration"
                    columns={["File", "State", ...(hidden.includes("application") ? [] : ["Application"]), "Changed"]}
                >
                    {files.map(file => (
                        <FileRow
                            key={file.id}
                            file={file}
                            hidden={hidden}
                            selectable={choices.includes(file)}
                            marked={marked.has(file.id)}
                            onMark={checked => mark(file.id, checked)}
                            onOpen={() => setShownFile(file)}
                        />
                    ))}
                </Ledger>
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

interface RowProps {
    readonly file: FoundFile;
    readonly hidden: readonly string[];
    readonly selectable: boolean;
    readonly marked: boolean;
    readonly onMark: (checked: boolean) => void;
    readonly onOpen: () => void;
}

function FileRow({file, hidden, selectable, marked, onMark, onOpen}: RowProps): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {path, size, state, instanceId, instanceName, instances, modifiedAt, draftId} = file;
    const {label, tone} = FILE_STATES[state];
    const note: string | undefined = explainAdoption(file) ?? (state === "candidate" ? explainFile(file) : undefined);

    return (
        <tr>
            <Cell>
                <span className="flex items-start">
                    {selectable && (
                        <Checkbox
                            label={<span className="sr-only">{path} on {instanceName}</span>}
                            checked={marked}
                            onChange={onMark}
                        />
                    )}
                    <span className="mt-0.5 min-w-0">
                        <button
                            type="button"
                            onClick={onOpen}
                            className="min-h-6 text-left font-mono text-code font-semibold break-all decoration-edge underline-offset-3 hover:underline"
                        >
                            {path}
                        </button>
                        <span className="block text-note text-ink-mute">
                            {formatBytes(size)}
                            {!hidden.includes("instance") && <> on {instanceName}</>}
                            {instances > 1 && `, the same on ${instances} instances`}
                        </span>
                    </span>
                </span>
            </Cell>
            <Cell label="State">
                <Status tone={tone}>{label}</Status>
                {note !== undefined && <span className="block max-w-md text-note text-ink-soft">{note}</span>}
                {draftId !== undefined && (
                    <Link
                        to="/$workspace/drafts/$draftId"
                        params={{workspace: slug, draftId}}
                        className="block text-note underline decoration-edge underline-offset-3"
                    >
                        Open the draft
                    </Link>
                )}
            </Cell>
            {!hidden.includes("application") && (
                <Cell label="Application">
                    <ScopeLink scopeId={file.applicationId} environmentId={file.environmentId} />
                    <span className="block text-note text-ink-mute">{findEnvironment(file.environmentId)?.name}</span>
                </Cell>
            )}
            <Cell label="Changed">
                <Moment at={modifiedAt} />
                {!hidden.includes("instance") && (
                    <Link
                        to="/$workspace/instances/$instanceId"
                        params={{workspace: slug, instanceId}}
                        className="block text-note text-ink-mute decoration-edge underline-offset-3 hover:underline"
                    >
                        Open {instanceName}
                    </Link>
                )}
            </Cell>
        </tr>
    );
}
