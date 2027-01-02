import {useQueries, useQuery} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useMemo, useRef, useState} from "react";
import type {DragEvent, KeyboardEvent, ReactElement} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {groupEntriesQuery, instancesQuery} from "@/api/queries";
import {assessInstance, needsAttention, pickWorst} from "@/features/fleet/condition";
import {describeHome} from "@/features/groups/group-text";
import {resolvePlacement, ScopeDialogs, ScopeItems, type ScopeAction} from "@/features/scopes/scope-actions";
import {pickView, type ScopeView} from "@/features/scopes/scope-view";
import {Button} from "@/ui/button";
import {CONTROL} from "@/ui/field";
import {Icon, type IconName} from "@/ui/icon";
import {ContextMenu, Item, Menu} from "@/ui/menu";
import {Glyph, type StatusTone} from "@/ui/status";

import {usePreference} from "./preference";
import {buildRows, isNested, listFound, listWanted, type TreeRow, type TreeState} from "./scope-rows";
import {useWorkspace} from "./workspace";

const KIND_ICONS: Readonly<Record<ScopeNode["scope"]["kind"], IconName>> = {
    root: "root",
    group: "group",
    application: "application",
};

/** Trees up to this size open fully. Larger ones open to their first level. */
const OPEN_CEILING = 80;

function parseClosed(stored: string | undefined): ReadonlySet<string> | undefined {
    return stored === undefined ? undefined : new Set(stored.split(",").filter(id => id !== ""));
}

function matchNodes(nodes: Iterable<ScopeNode>, text: string): readonly ScopeNode[] {
    const terms: readonly string[] = text.toLowerCase().split(/\s+/).filter(term => term !== "");

    return [...nodes].filter(({scope}) => {
        const haystack = `${scope.path} ${scope.name}`.toLowerCase();

        return scope.kind !== "root" && terms.every(term => haystack.includes(term));
    });
}

/** Carries the worst condition of each application up to every ancestor. */
function useTones(): ReadonlyMap<string, StatusTone> {
    const {id, environment, findScope, holds} = useWorkspace();

    const {data} = useQuery({
        ...instancesQuery(id, {environmentId: environment?.id}),
        enabled: holds("instance.read"),
    });

    return useMemo(() => {
        const tones = new Map<string, StatusTone>();

        for (const instance of data ?? []) {
            const {tone} = assessInstance(instance);

            if (!needsAttention(tone)) {
                continue;
            }

            for (const {scope} of traceLineage(findScope(instance.applicationId))) {
                tones.set(scope.id, pickWorst(tones.get(scope.id), tone));
            }
        }

        return tones;
    }, [data, findScope]);
}

type Page = Schema<"GroupMemberPage">;

function listItems(results: readonly {readonly data: Page | undefined}[]): readonly (Page["items"] | undefined)[] {
    return results.map(({data}) => data?.items);
}

/** Reads what the open groups include. A workspace in which nothing is included sends no request. */
function useEntries({closed, opened}: Omit<TreeState, "entries">): TreeState["entries"] {
    const {id, tree} = useWorkspace();
    const wanted: readonly string[] = useMemo(() => listWanted(tree, {closed, opened}), [tree, closed, opened]);

    const results = useQueries({
        queries: wanted.map(scopeId =>
            groupEntriesQuery(id, scopeId, tree.nodes.has(scopeId) ? "included" : undefined)),
        combine: listItems,
    });

    return useMemo(() => new Map(wanted.flatMap((scopeId, index) => {
        const items = results[index];

        return items === undefined ? [] : [[scopeId, items] as const];
    })), [wanted, results]);
}

interface RowProps {
    readonly row: TreeRow;
    readonly view: string | undefined;
    readonly tone: StatusTone | undefined;
    readonly selected: boolean;
    readonly focusable: boolean;
    readonly flat: boolean;
    /** Something is being dragged over this row that can be dropped there. */
    readonly receiving: boolean;
    readonly onToggle: () => void;
    readonly onOpen: () => void;
    readonly onIntend: (action: ScopeAction) => void;
    readonly onDrag: (node: ScopeNode | undefined) => void;
    readonly onHover: (event: DragEvent) => void;
    readonly onDrop: (event: DragEvent) => void;
}

function ScopeRow(props: RowProps): ReactElement {
    const {row, view, tone, selected, focusable, flat, receiving, onToggle, onOpen, onIntend} = props;
    const {onDrag, onHover, onDrop} = props;
    const {node, depth, holder, home, open} = row;
    const {scope} = node;
    const {slug, name, can, holds} = useWorkspace();
    const known: boolean = scope.createdAt !== "";

    const manageable: boolean = known
        && (can("scope.manage", {scopeId: scope.id}) || (scope.kind !== "root" && holds("group.manage")));

    const destination: ScopeView = pickView(view, scope.kind);
    const label: string = scope.kind === "root" ? name : scope.name;
    const place: string | undefined = holder === undefined ? undefined : describeHome(home, name);
    const items: ReactElement = <ScopeItems node={node} holder={holder} onIntend={onIntend} />;

    const line: ReactElement = (
        <div
            role="treeitem"
            data-row={row.key}
            aria-label={place === undefined ? label : `${label}. ${place}`}
            aria-description={tone === undefined ? undefined : "Needs attention"}
            aria-level={flat ? 1 : depth + 1}
            aria-expanded={open}
            aria-selected={selected}
            tabIndex={focusable ? 0 : -1}
            draggable={manageable && scope.kind !== "root"}
            onDragStart={event => {
                event.dataTransfer.setData("text/plain", scope.name);

                onDrag(node);
            }}
            onDragEnd={() => onDrag(undefined)}
            onDragOver={onHover}
            onDrop={onDrop}
            className={`group/row relative flex h-7 items-center -outline-offset-2 pointer-coarse:h-11 ${selected ? "bg-here-wash" : "hover:bg-hover"} ${receiving ? "outline-2 outline-here" : ""}`}
        >
            {selected && <span aria-hidden="true" className="absolute inset-y-0 left-0 w-0.5 bg-azure" />}
            {!flat && Array.from({length: depth}, (_, index) => (
                <span
                    key={index}
                    aria-hidden="true"
                    className="absolute inset-y-0 w-px bg-rule"
                    style={{left: `${20 + index * 15}px`}}
                />
            ))}
            <Link
                to="/$workspace/scopes/$scopeId/$view"
                params={{workspace: slug, scopeId: scope.id, view: destination}}
                search={previous => ({env: previous.env})}
                tabIndex={-1}
                title={place}
                draggable={false}
                data-resource
                onClick={onOpen}
                className={`flex h-full min-w-0 flex-1 items-center gap-2 pr-3 ${selected ? "font-medium" : ""}`}
                style={{paddingLeft: flat ? "13px" : `${13 + depth * 15}px`}}
            >
                <span
                    aria-hidden="true"
                    className={`grid size-4 place-items-center ${selected ? "text-here" : "text-ink-mute"}`}
                    onClick={event => {
                        if (open !== undefined && depth > 0) {
                            event.preventDefault();
                            event.stopPropagation();

                            onToggle();
                        }
                    }}
                >
                    {open !== undefined && depth > 0
                        ? <Icon name={open ? "down" : "right"} />
                        : <Icon name={KIND_ICONS[scope.kind]} />}
                </span>
                <span className="min-w-0 flex-1 truncate">
                    {label}{" "}
                    {place !== undefined && (
                        <span className="ml-0.5 font-normal text-ink-mute">
                            <Icon name="link" size={12} className="mr-1 inline align-[-1px]" />
                            {place}
                        </span>
                    )}
                    {flat && node.depth > 1 && (
                        <span className="ml-1.5 font-normal text-ink-mute">{node.parent?.scope.path}</span>
                    )}
                </span>
                {tone !== undefined && (
                    <span
                        className={manageable
                            ? "pointer-fine:group-focus-within/row:invisible pointer-fine:group-hover/row:invisible"
                            : ""}
                    >
                        <Glyph tone={tone} />
                    </span>
                )}
            </Link>
            {manageable && (
                <Menu
                    trigger={(
                        <button
                            type="button"
                            tabIndex={focusable ? 0 : -1}
                            aria-label={`Actions for ${label}`}
                            className="mr-1.5 grid size-6 place-items-center rounded-xs text-ink-mute opacity-0 pointer-fine:absolute pointer-fine:right-0.5 group-focus-within/row:opacity-100 group-hover/row:opacity-100 hover:bg-rule hover:text-ink aria-expanded:opacity-100 pointer-coarse:size-9 pointer-coarse:opacity-100"
                        >
                            <Icon name="more" />
                        </button>
                    )}
                >
                    {items}
                </Menu>
            )}
        </div>
    );

    return manageable ? <ContextMenu items={items}>{line}</ContextMenu> : line;
}

export function ScopeTree({onOpen}: {readonly onOpen?: () => void}): ReactElement | null {
    const workspace = useWorkspace();
    const {id, slug, tree, can} = workspace;
    const {scopeId, view} = useParams({strict: false});
    const [stored, storeClosed] = usePreference(`closed.${id}`);
    const [opened, setOpenedKeys] = useState<ReadonlySet<string>>(new Set());
    const [filter, setFilterText] = useState("");
    const [intent, setScopeIntent] = useState<ScopeAction>();
    const [cursor, setCursorKey] = useState<string>();
    const [dragged, setDraggedNode] = useState<ScopeNode>();
    const [hovered, setHoveredKey] = useState<string>();
    const container = useRef<HTMLDivElement>(null);
    const navigate = useNavigate();
    const tones: ReadonlyMap<string, StatusTone> = useTones();

    const closed: ReadonlySet<string> = useMemo(() => {
        const chosen: ReadonlySet<string> | undefined = parseClosed(stored);

        if (chosen !== undefined || tree.nodes.size <= OPEN_CEILING) {
            return chosen ?? new Set();
        }

        return new Set([...tree.nodes.values()]
            .filter(node => node.depth > 0 && (node.children.length > 0 || node.scope.includes))
            .map(node => node.scope.id));
    }, [stored, tree]);

    const entries: TreeState["entries"] = useEntries({closed, opened});
    const flat: boolean = filter.trim() !== "";

    const rows: readonly TreeRow[] = useMemo(() => flat
        ? listFound(matchNodes(tree.nodes.values(), filter))
        : buildRows(tree, {closed, opened, entries}), [flat, filter, tree, closed, opened, entries]);

    if (tree.root === undefined) {
        return null;
    }

    const root: ScopeNode = tree.root;
    const current: TreeRow | undefined = rows.find(row => row.key === cursor);

    // Something can appear several times. The entry that was opened stays marked, and otherwise the one at home.
    const selected: string | undefined = current?.node.scope.id === scopeId
        ? cursor
        : rows.find(row => row.node.scope.id === scopeId)?.key;

    const focusable: string | undefined = current?.key ?? selected ?? rows[0]?.key;

    function toggle({key, node}: TreeRow): void {
        const nested: boolean = isNested(key);
        const next = new Set(nested ? opened : closed);
        const entry: string = nested ? key : node.scope.id;

        if (!next.delete(entry)) {
            next.add(entry);
        }

        if (nested) {
            setOpenedKeys(next);
        } else {
            // A leading comma keeps "nothing is closed" distinct from having no preference.
            storeClosed(`,${[...next].join(",")}`);
        }
    }

    function focusRow(row: TreeRow | undefined): void {
        if (row === undefined) {
            return;
        }

        setCursorKey(row.key);

        container.current?.querySelector<HTMLElement>(`[data-row="${row.key}"]`)?.focus();
    }

    function handleKeys(event: KeyboardEvent): void {
        const element: HTMLElement | undefined = event.target instanceof HTMLElement ? event.target : undefined;
        const index: number = rows.findIndex(row => row.key === element?.dataset["row"]);
        const row: TreeRow | undefined = rows[index];

        // Keys pressed on the action button inside a row belong to that button.
        if (row === undefined || event.ctrlKey || event.metaKey || event.altKey || element?.role !== "treeitem") {
            return;
        }

        const below: TreeRow | undefined = rows[index + 1];

        switch (event.key) {
            case "Enter":
            case " ":
                element.querySelector("a")?.click();

                break;
            case "ArrowDown":
                focusRow(below);

                break;
            case "ArrowUp":
                focusRow(rows[index - 1]);

                break;
            case "Home":
                focusRow(rows[0]);

                break;
            case "End":
                focusRow(rows.at(-1));

                break;
            case "ArrowRight":
                if (row.open === false) {
                    toggle(row);
                } else if (below?.above === row.key) {
                    focusRow(below);
                }

                break;
            case "ArrowLeft":
                if (row.open === true && row.depth > 0) {
                    toggle(row);
                } else {
                    focusRow(rows.find(item => item.key === row.above));
                }

                break;
            default:
                if (event.key.length !== 1) {
                    return;
                }

                focusRow([...rows.slice(index + 1), ...rows.slice(0, index)]
                    .find(item => item.node.scope.name.toLowerCase().startsWith(event.key.toLowerCase())));
        }

        event.preventDefault();
    }

    function hover(event: DragEvent, {key, node}: TreeRow): void {
        const accepted: boolean = dragged !== undefined
            && tree.nodes.has(node.scope.id)
            && resolvePlacement(workspace, dragged, node) !== undefined;

        setHoveredKey(accepted ? key : undefined);

        if (accepted) {
            event.preventDefault();
        }
    }

    function drop(event: DragEvent, target: ScopeNode): void {
        event.preventDefault();

        if (dragged !== undefined) {
            setScopeIntent({kind: "drop", node: dragged, target});
        }

        setDraggedNode(undefined);
        setHoveredKey(undefined);
    }

    function openFirst(event: KeyboardEvent): void {
        const first: TreeRow | undefined = rows[0];

        if (event.key === "Enter" && flat && first !== undefined) {
            void navigate({
                to: "/$workspace/scopes/$scopeId/$view",
                params: {workspace: slug, scopeId: first.node.scope.id, view: "state"},
                search: previous => ({env: previous.env}),
            });

            setFilterText("");

            onOpen?.();
        } else if (event.key === "ArrowDown") {
            event.preventDefault();

            focusRow(first);
        } else if (event.key === "Escape") {
            setFilterText("");
        }
    }

    return (
        <div className="flex min-h-0 flex-1 flex-col">
            <div className="flex items-center gap-1 py-2 pr-1.5 pl-2">
                <label className="relative flex min-w-0 flex-1 items-center">
                    <Icon name="search" size={14} className="pointer-events-none absolute left-2 text-ink-mute" />
                    <span className="sr-only">Find an application or group</span>
                    <input
                        type="search"
                        value={filter}
                        placeholder="Find application"
                        onChange={event => setFilterText(event.target.value)}
                        onKeyDown={openFirst}
                        className={`${CONTROL} h-7 pr-2 pl-7 pointer-coarse:h-10`}
                    />
                </label>
                {can("scope.manage") && (
                    <Menu trigger={<Button small tone="quiet" icon="add" aria-label="Add to the workspace" />}>
                        <Item icon="application" onSelect={() => setScopeIntent({kind: "application", node: root})}>
                            New application
                        </Item>
                        <Item icon="group" onSelect={() => setScopeIntent({kind: "group", node: root})}>New group</Item>
                    </Menu>
                )}
            </div>
            <div
                ref={container}
                role="tree"
                aria-label="Applications"
                onKeyDown={handleKeys}
                className="min-h-0 flex-1 overflow-y-auto pb-6"
            >
                {rows.map(row => (
                    <ScopeRow
                        key={row.key}
                        row={row}
                        view={view}
                        flat={flat}
                        tone={row.open === true ? undefined : tones.get(row.node.scope.id)}
                        selected={row.key === selected}
                        focusable={row.key === focusable}
                        receiving={row.key === hovered}
                        onToggle={() => toggle(row)}
                        onOpen={() => {
                            setCursorKey(row.key);

                            onOpen?.();
                        }}
                        onIntend={setScopeIntent}
                        onDrag={node => {
                            setDraggedNode(node);
                            setHoveredKey(undefined);
                        }}
                        onHover={event => hover(event, row)}
                        onDrop={event => drop(event, row.node)}
                    />
                ))}
                {rows.length === 0 && <p className="px-3.5 py-2 text-ink-mute">No match for “{filter.trim()}”.</p>}
            </div>
            {intent !== undefined && (
                <ScopeDialogs action={intent} onIntend={setScopeIntent} onClose={() => setScopeIntent(undefined)} />
            )}
        </div>
    );
}
