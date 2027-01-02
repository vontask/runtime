import {useNavigate, useSearch} from "@tanstack/react-router";
import {useCallback, useMemo, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {FileCrumbs, listSteps} from "@/features/files/file-crumbs";
import {FileFrame, TreeFilter, useTreePanel} from "@/features/files/file-frame";
import {useKeep, useMarked, type FileKeep} from "@/features/files/file-keep";
import {useFolders, useMode} from "@/features/files/file-mode";
import type {FileNode} from "@/features/files/file-nodes";
import {FileOverview, useRecent, type OverviewEntry} from "@/features/files/file-overview";
import {FileTree, type NodeLook} from "@/features/files/file-tree";
import {countNoun} from "@/features/groups/group-text";
import {EXPOSURE_PERMISSION, PROTECTION_PERMISSION, type Conversion} from "@/features/secrets/conversion-access";
import {ConversionDialog} from "@/features/secrets/conversion-dialog";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Divider, Item as MenuItem, Menu} from "@/ui/menu";
import {Empty} from "@/ui/notice";
import {SearchField} from "@/ui/toolbar";

import {AddDialog} from "./add-dialog";
import {EntryItems, findHeld, useEntryActions} from "./entry-actions";
import {parseKey, readPlace, writeFolder, writeItem, type AddressStyle} from "./item-address";
import {nameState} from "./item-badges";
import {ItemList, pickShape} from "./item-list";
import {identifyNode, layItems, VARIABLES, WORKLOAD_NAME, type ItemNodes} from "./item-nodes";
import {ItemPane, nameOwned, type EditSession} from "./item-pane";
import {assessItem, describeOrigin, type DeployedFiles, type ItemState} from "./item-state";
import type {Item} from "./items";
import type {EntryKind, Held, Layer} from "./layers";
import {VariableChooser} from "./variable-chooser";

interface BrowserProps {
    readonly node: ScopeNode;
    readonly items: readonly Item[];
    readonly layers: readonly Layer[];
    readonly effective: Schema<"Effective"> | undefined;
    readonly style: AddressStyle;
    /** Chooses between this and the live files, where both exist. */
    readonly lead?: ReactNode;
    readonly note: ReactNode;
    /** What an instance runs, to tell what is published but not deployed on it. */
    readonly files?: DeployedFiles | undefined;
    /** Explains that a file is only on the instance, and can begin it with a text. */
    readonly absence?: (path: string, begin: ((text: string) => void) | undefined) => ReactNode;
}

type Adding = "file" | "asset" | "variable";

/** The configuration of one place as files, in a tree or one folder at a time, with the open entry beside it. */
export function ConfigurationBrowser(props: BrowserProps): ReactElement {
    const {node, items, layers, effective, style, lead, note, files, absence} = props;
    const {environment, can, name: root} = useWorkspace();
    const {scope} = node;
    const {id: scopeId} = scope;
    const navigate = useNavigate();
    const address = useSearch({strict: false});
    const {key: selected, folder} = readPlace(address);
    const keep: FileKeep = useKeep();
    const marked: ReadonlySet<string> = useMarked(keep);
    const actions = useEntryActions();
    const panel = useTreePanel();
    const [mode] = useMode();
    const [filter, setFilterText] = useState("");
    const [adding, setAddKind] = useState<{readonly kind: Adding; readonly folder: string}>();
    /** Grows when a menu asks for an editor, so that an open entry shows it too. */
    const [edition, setPaneEdition] = useState(0);
    const [choosing, setChooserOpen] = useState(false);
    const [conversion, setCurrentConversion] = useState<Conversion>();
    const everything: ItemNodes = useMemo(() => layItems(items, ""), [items]);
    const shown: ItemNodes = useMemo(() => layItems(items, filter), [items, filter]);
    const wide: boolean = can("config.write", {scopeId});
    const place = {scopeId, environmentId: environment?.id};
    const editable: boolean = can("config.write", place);
    const target = parseKey(selected);

    const current: Item | undefined = items.find(({key}) => key === selected)
        ?? (target === undefined || selected === undefined
            ? undefined
            : {key: selected, ...target, provenance: [], held: [], file: undefined, variable: undefined});

    const open: string | undefined = current === undefined ? undefined : identifyNode(current);
    const {opened, toggle, collapse} = useFolders(scopeId, open);
    const recent: readonly string[] = useRecent(scopeId, open);
    const searching: boolean = filter.trim() !== "";
    const unfolded: ReadonlySet<string> = searching ? new Set(shown.folders.keys()) : opened;

    const convertible: boolean = editable
        && (can(PROTECTION_PERMISSION, place) || can(EXPOSURE_PERMISSION, place))
        && items.some(({kind, held}) => kind === "variable" && held.some(({entry}) => entry !== undefined));

    const unsaved = useCallback(
        ({key}: Item): boolean => marked.has(nameOwned(scopeId, environment?.id, key)),
        [marked, scopeId, environment?.id],
    );

    function openItem(key: string): void {
        panel.setDrawn(false);

        setChooserOpen(false);

        void navigate({to: ".", search: previous => ({...previous, ...writeItem(key, style)})});
    }

    function openFolder(path: string): void {
        panel.setDrawn(false);

        setChooserOpen(false);

        void navigate({to: ".", search: previous => ({...previous, ...writeFolder(path)})});
    }

    function edit(key: string, kind: EntryKind, held: Held | undefined): void {
        const general: boolean = held?.environmentId === undefined && wide;

        const owner: string = nameOwned(scopeId, environment?.id, key);
        const session: EditSession = {kind, environment: general ? undefined : environment};

        // Unsaved work stays open until somebody saves it or gives it up.
        if (!keep.unsaved().has(owner)) {
            keep.write(owner, "session", session);

            setPaneEdition(edition + 1);
        }

        openItem(key);
    }

    function drawItems(item: Item): ReactElement {
        const specific: Held | undefined = environment === undefined ? undefined : findHeld(item, environment.id);
        const held: Held | undefined = specific ?? findHeld(item, undefined);

        return (
            <>
                <MenuItem icon="right" onSelect={() => openItem(item.key)}>Open</MenuItem>
                {editable && (
                    <>
                        <Divider />
                        <EntryItems
                            item={item}
                            held={held}
                            actions={actions}
                            onEdit={kind => edit(item.key, kind, held)}
                        />
                    </>
                )}
                {item.kind !== "workload" && (
                    <>
                        <Divider />
                        <MenuItem icon="copy" onSelect={() => void navigator.clipboard.writeText(item.path)}>
                            {item.kind === "file" ? "Copy path" : "Copy name"}
                        </MenuItem>
                    </>
                )}
            </>
        );
    }

    function drawAdditions(inside: string): ReactElement | false {
        const workload: boolean = items.some(({kind}) => kind === "workload");

        return editable && (
            <>
                {inside !== VARIABLES && (
                    <>
                        <MenuItem icon="file" onSelect={() => setAddKind({kind: "file", folder: inside})}>
                            File
                        </MenuItem>
                        <MenuItem icon="asset" onSelect={() => setAddKind({kind: "asset", folder: inside})}>
                            Asset
                        </MenuItem>
                    </>
                )}
                {(inside === "" || inside === VARIABLES) && (
                    <MenuItem icon="variable" onSelect={() => setAddKind({kind: "variable", folder: ""})}>
                        Variable
                    </MenuItem>
                )}
                {inside === "" && !workload && (
                    <MenuItem icon="workload" onSelect={() => openItem("workload:workload")}>
                        {WORKLOAD_NAME}
                    </MenuItem>
                )}
            </>
        );
    }

    function drawMenu(entry: FileNode<Item> | undefined): ReactNode {
        if (entry?.value !== undefined) {
            return drawItems(entry.value);
        }

        const path: string = entry?.path ?? "";

        return (
            <>
                <MenuItem icon="folder-open" onSelect={() => openFolder(path)}>
                    {path === "" ? "Show all files" : "Show this folder"}
                </MenuItem>
                {path === VARIABLES && convertible && (
                    <MenuItem icon="lock" onSelect={() => setChooserOpen(true)}>Convert variables</MenuItem>
                )}
                {path !== "" && path !== VARIABLES && (
                    <MenuItem icon="copy" onSelect={() => void navigator.clipboard.writeText(path)}>Copy path</MenuItem>
                )}
                {path === "" && opened.size > 0 && (
                    <MenuItem icon="up" onSelect={collapse}>Close all folders</MenuItem>
                )}
                {editable && <Divider />}
                {drawAdditions(path)}
            </>
        );
    }

    function look(entry: FileNode<Item>, unfurled: boolean): NodeLook {
        const {name, value} = entry;

        if (value === undefined) {
            return {icon: pickShape(entry, undefined, unfurled), label: name};
        }

        const state: ItemState = assessItem(value, scopeId, files);
        const {standing, draft, deployed, mandatory} = state;
        const tone: string = draft === undefined ? standing === "inherited" ? "text-ink-soft" : "" : "text-here";

        return {
            icon: pickShape(entry, state),
            label: <span className={standing === "excluded" ? "text-ink-mute line-through" : tone}>{name}</span>,
            title: [
                nameState(state),
                describeOrigin(value.provenance, layers, root),
                deployed === false ? "Not deployed on this instance yet" : undefined,
            ].filter(Boolean).join(". "),
            marks: (
                <span className="flex items-center gap-1.5 text-note text-ink-mute">
                    {mandatory && <Icon name="lock" size={12} />}
                    {unsaved(value) && <span className="text-warn">Unsaved</span>}
                    {draft !== undefined && <span className="text-here">Draft</span>}
                    {draft === undefined && standing === "override" && "Override"}
                    {draft === undefined && standing === "excluded" && "Left out"}
                    {deployed === false && "Not deployed"}
                </span>
            ),
        };
    }

    function drawContent(): ReactElement {
        if (choosing) {
            return (
                <div className="min-h-0 flex-1 overflow-y-auto">
                    <VariableChooser
                        items={items.filter(({kind}) => kind === "variable")}
                        onConvert={(wanted, chosen) => setCurrentConversion({target: wanted, entries: chosen})}
                        onClose={() => setChooserOpen(false)}
                    />
                </div>
            );
        }

        if (current !== undefined) {
            const missing: boolean = absence !== undefined && current.kind === "file";

            return (
                <ItemPane
                    key={`${current.key}/${environment?.id ?? ""}/${edition}`}
                    node={node}
                    item={current}
                    layers={layers}
                    effective={effective}
                    files={files}
                    absence={missing ? begin => absence?.(current.path, editable ? begin : undefined) : undefined}
                    onClose={() => openFolder("")}
                />
            );
        }

        return drawFolder();
    }

    function drawFolder(): ReactElement {
        const plain: boolean = folder !== VARIABLES;

        const name: string = folder === ""
            ? "All files"
            : plain ? folder.slice(folder.lastIndexOf("/") + 1) : "Variables";

        const content = everything.folders.get(folder) ?? [];
        const inside: string = folder === "" ? "" : `${folder}/`;

        const listed: readonly FileNode<Item>[] = searching && mode === "explorer"
            ? [...shown.folders.values()].flat()
                .filter(({path, value}) => value !== undefined && path.startsWith(inside))
            : content;

        const additions: ReactElement | false = drawAdditions(folder);

        // The tree lists the top already. In a narrow window, or while the tree is hidden, only the list does.
        const beside: boolean = mode === "tree" && panel.open && folder === "" && items.length > 0;

        return (
            <div className="min-h-0 flex-1 overflow-y-auto px-4 pb-6">
                <div className="sticky top-0 z-10 flex min-h-11 flex-wrap items-center gap-2 bg-sheet py-1.5">
                    <FileCrumbs
                        folder
                        steps={plain ? listSteps("All files", folder) : [{name: "All files", path: ""}]}
                        name={name}
                        place={folder}
                    />
                    <span className="ml-auto flex flex-wrap items-center justify-end gap-2">
                        {mode === "explorer" && (
                            <SearchField
                                label="Find a file"
                                placeholder="Find a file"
                                value={filter}
                                className="w-60 max-sm:w-44"
                                onChange={setFilterText}
                            />
                        )}
                        {!plain && convertible && (
                            <Button small onClick={() => setChooserOpen(true)}>Convert</Button>
                        )}
                        {additions !== false && (
                            <Menu trigger={<Button small icon="add">Add</Button>}>{additions}</Menu>
                        )}
                    </span>
                </div>
                {beside && <div className="max-md:hidden">{drawOverview()}</div>}
                {listed.length > 0 && (
                    <div className={beside ? "md:hidden" : ""}>
                        <ItemList
                            key={folder}
                            nodes={listed}
                            found={searching && mode === "explorer"}
                            scopeId={scopeId}
                            layers={layers}
                            files={files}
                            style={style}
                            unsaved={unsaved}
                            editable={editable}
                            menu={drawMenu}
                        />
                    </div>
                )}
                {listed.length === 0 && drawVacancy()}
            </div>
        );
    }

    function drawOverview(): ReactElement {
        const subject: string = scope.kind === "root" ? root : scope.name;
        const states = items.map(item => ({item, state: assessItem(item, scopeId, files)}));
        const owner: string = nameOwned(scopeId, environment?.id, "");
        const published = states.filter(({state}) => state.draft === undefined);

        function count(kind: Item["kind"]): number {
            return items.filter(item => item.kind === kind).length;
        }

        function write(key: string, detail?: string): OverviewEntry {
            const {kind, path} = parseKey(key) ?? {kind: "file", path: key};
            const item: Item | undefined = items.find(entry => entry.key === key);
            const label: string = kind === "workload" ? WORKLOAD_NAME : path;
            const entry: FileNode<Item> = {path, name: label, kind: "file", value: item};

            return {
                key,
                icon: pickShape(entry, item === undefined ? undefined : assessItem(item, scopeId, files)),
                label,
                detail,
                search: writeItem(key, style),
            };
        }

        function trace({key, provenance}: Item): OverviewEntry {
            return write(key, describeOrigin(provenance, layers, root));
        }

        return (
            <FileOverview
                summary={(
                    <>
                        {countNoun(count("file"), "file")} and {countNoun(count("variable"), "variable")} in{" "}
                        {subject}. Choose one in the tree to open it.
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
                        title: "In your draft",
                        note: "These changes wait until you publish the draft.",
                        entries: states
                            .filter(({state}) => state.draft !== undefined)
                            .map(({item, state}) => write(item.key, nameState(state))),
                    },
                    {
                        title: "Published, but not deployed",
                        note: "This instance still runs the previous version.",
                        entries: published
                            .filter(({state}) => state.deployed === false)
                            .map(({item}) => trace(item)),
                    },
                    {
                        title: "Overridden here",
                        note: `${subject} changes what it inherits.`,
                        entries: published
                            .filter(({state}) => state.standing === "override")
                            .map(({item}) => trace(item)),
                    },
                    {
                        title: "Left out",
                        note: `Inherited, but not used in ${subject}.`,
                        entries: published
                            .filter(({state}) => state.standing === "excluded")
                            .map(({item}) => trace(item)),
                    },
                    {
                        title: "Opened recently",
                        entries: recent.flatMap(path => items
                            .filter(item => identifyNode(item) === path)
                            .map(trace)),
                    },
                ]}
            />
        );
    }

    function drawVacancy(): ReactElement {
        const subject: string = scope.kind === "root" ? root : scope.name;

        if (searching && mode === "explorer") {
            return (
                <Empty
                    title={`Nothing matches “${filter.trim()}”`}
                    action={<Button onClick={() => setFilterText("")}>Clear the search</Button>}
                />
            );
        }

        if (items.length > 0) {
            return (
                <Empty
                    title="This folder isn’t in the configuration"
                    action={<Button onClick={() => openFolder("")}>Show all files</Button>}
                >
                    A folder exists here only while at least one file in it is part of the configuration.
                </Empty>
            );
        }

        return (
            <Empty title={`Nothing is set in ${subject}`}>
                {scope.kind === "application"
                    ? "Add its container and resources, its files, and its variables. What applications share belongs "
                        + "in a group."
                    : `Anything added here applies to every application in ${subject}.`}
            </Empty>
        );
    }

    return (
        <FileFrame
            lead={lead}
            note={note}
            brief={current !== undefined}
            panel={panel}
            tree={(
                <>
                    <TreeFilter
                        value={filter}
                        onChange={setFilterText}
                        actions={editable && (
                            <Menu
                                trigger={<Button small tone="quiet" icon="add" aria-label="Add to the configuration" />}
                            >
                                {drawAdditions("")}
                            </Menu>
                        )}
                    />
                    <FileTree
                        label="Configuration"
                        read={shown.read}
                        opened={unfolded}
                        selected={open}
                        draw={look}
                        menu={drawMenu}
                        onToggle={toggle}
                        onOpen={({value}) => value !== undefined && openItem(value.key)}
                    />
                    {searching && (shown.folders.get("")?.length ?? 0) === 0 && (
                        <p className="px-3 pb-3 text-ink-mute">Nothing matches “{filter.trim()}”.</p>
                    )}
                </>
            )}
        >
            {drawContent()}
            {actions.dialog}
            {conversion !== undefined && (
                <ConversionDialog
                    {...conversion}
                    onDone={() => setChooserOpen(false)}
                    onClose={() => setCurrentConversion(undefined)}
                />
            )}
            {adding !== undefined && (
                <AddDialog
                    {...adding}
                    subject={scope.kind === "root" ? root : scope.name}
                    onAdd={key => {
                        setAddKind(undefined);

                        edit(key, adding.kind, undefined);
                    }}
                    onClose={() => setAddKind(undefined)}
                />
            )}
        </FileFrame>
    );
}
