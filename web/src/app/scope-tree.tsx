import {useQuery} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useMemo, useRef, useState} from "react";
import type {KeyboardEvent, ReactElement} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import {instancesQuery} from "@/api/queries";
import {assessInstance, needsAttention, pickWorst} from "@/features/fleet/condition";
import {ScopeDialog, type ScopeIntent} from "@/features/scopes/scope-dialog";
import {isView, type ScopeView} from "@/features/scopes/scope-view";
import {Button} from "@/ui/button";
import {Icon, type IconName} from "@/ui/icon";
import {Item, Menu} from "@/ui/menu";
import {Glyph, type StatusTone} from "@/ui/status";

import {usePreference} from "./preference";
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

function flattenTree(node: ScopeNode, closed: ReadonlySet<string>): readonly ScopeNode[] {
    if (closed.has(node.scope.id)) {
        return [node];
    }

    return [node, ...node.children.flatMap(child => flattenTree(child, closed))];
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

interface RowProps {
    readonly node: ScopeNode;
    readonly view: ScopeView;
    readonly tone: StatusTone | undefined;
    readonly selected: boolean;
    readonly focusable: boolean;
    readonly expanded: boolean | undefined;
    readonly flat: boolean;
    readonly onToggle: () => void;
    readonly onOpen: () => void;
    readonly onIntend: (intent: ScopeIntent) => void;
}

function ScopeRow(props: RowProps): ReactElement {
    const {node, view, tone, selected, focusable, expanded, flat, onToggle, onOpen, onIntend} = props;
    const {scope} = node;
    const {slug, name, can} = useWorkspace();
    const manageable: boolean = can("scope.manage", {scopeId: scope.id});
    const destination: ScopeView = view === "releases" && scope.kind !== "application" ? "state" : view;

    return (
        <div
            role="treeitem"
            data-scope={scope.id}
            aria-label={scope.kind === "root" ? name : scope.name}
            aria-description={tone === undefined ? undefined : "Needs attention"}
            aria-level={flat ? 1 : node.depth + 1}
            aria-expanded={expanded}
            aria-selected={selected}
            tabIndex={focusable ? 0 : -1}
            className={`group/row relative flex h-8 items-center -outline-offset-2 pointer-coarse:h-11 ${selected ? "bg-sheet" : "hover:bg-hover"}`}
        >
            {selected && <span aria-hidden="true" className="absolute inset-y-0 left-0 w-[3px] bg-here" />}
            {!flat && Array.from({length: node.depth}, (_, index) => (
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
                onClick={onOpen}
                className={`flex h-full min-w-0 flex-1 items-center gap-2 pr-3 ${selected ? "font-semibold" : ""}`}
                style={{paddingLeft: flat ? "13px" : `${13 + node.depth * 15}px`}}
            >
                <span
                    aria-hidden="true"
                    className={`grid size-4 place-items-center ${selected ? "text-here" : "text-ink-mute"}`}
                    onClick={event => {
                        if (expanded !== undefined && node.depth > 0) {
                            event.preventDefault();
                            event.stopPropagation();

                            onToggle();
                        }
                    }}
                >
                    {expanded !== undefined && node.depth > 0
                        ? <Icon name={expanded ? "down" : "right"} />
                        : <Icon name={KIND_ICONS[scope.kind]} />}
                </span>
                <span className="min-w-0 flex-1 truncate">
                    {scope.kind === "root" ? name : scope.name}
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
                            aria-label={`Actions for ${scope.name}`}
                            className="mr-1.5 grid size-6 place-items-center rounded-xs text-ink-mute opacity-0 pointer-fine:absolute pointer-fine:right-0.5 group-focus-within/row:opacity-100 group-hover/row:opacity-100 hover:bg-rule hover:text-ink aria-expanded:opacity-100 pointer-coarse:size-9 pointer-coarse:opacity-100"
                        >
                            <Icon name="more" />
                        </button>
                    )}
                >
                    {scope.kind !== "application" && (
                        <>
                            <Item icon="application" onSelect={() => onIntend({kind: "application", node})}>
                                New application
                            </Item>
                            <Item icon="group" onSelect={() => onIntend({kind: "group", node})}>New group</Item>
                        </>
                    )}
                    {scope.kind !== "root" && (
                        <Item icon="draft" onSelect={() => onIntend({kind: "edit", node})}>Rename or move</Item>
                    )}
                </Menu>
            )}
        </div>
    );
}

export function ScopeTree({onOpen}: {readonly onOpen?: () => void}): ReactElement | null {
    const {id, slug, tree, can} = useWorkspace();
    const {scopeId, view: segment} = useParams({strict: false});
    const [stored, storeClosed] = usePreference(`closed.${id}`);
    const [filter, setFilterText] = useState("");
    const [intent, setScopeIntent] = useState<ScopeIntent>();
    const [cursor, setCursorId] = useState<string>();
    const container = useRef<HTMLDivElement>(null);
    const navigate = useNavigate();
    const tones: ReadonlyMap<string, StatusTone> = useTones();

    const closed: ReadonlySet<string> = useMemo(() => {
        const chosen: ReadonlySet<string> | undefined = parseClosed(stored);

        if (chosen !== undefined || tree.nodes.size <= OPEN_CEILING) {
            return chosen ?? new Set();
        }

        return new Set([...tree.nodes.values()]
            .filter(node => node.depth > 0 && node.children.length > 0)
            .map(node => node.scope.id));
    }, [stored, tree]);

    const flat: boolean = filter.trim() !== "";

    const rows: readonly ScopeNode[] = useMemo(() => {
        if (flat) {
            return matchNodes(tree.nodes.values(), filter);
        }

        return tree.root === undefined ? [] : flattenTree(tree.root, closed);
    }, [flat, filter, tree, closed]);

    if (tree.root === undefined) {
        return null;
    }

    const root: ScopeNode = tree.root;
    const preferred: string | undefined = cursor ?? scopeId;
    const focusable: string | undefined = rows.some(row => row.scope.id === preferred) ? preferred : rows[0]?.scope.id;
    const view: ScopeView = isView(segment) ? segment : "state";

    function toggle(target: string): void {
        const next = new Set(closed);

        if (!next.delete(target)) {
            next.add(target);
        }

        // A leading comma keeps "nothing is closed" distinct from having no preference.
        storeClosed(`,${[...next].join(",")}`);
    }

    function focusRow(node: ScopeNode | undefined): void {
        if (node === undefined) {
            return;
        }

        setCursorId(node.scope.id);

        container.current?.querySelector<HTMLElement>(`[data-scope="${node.scope.id}"]`)?.focus();
    }

    function handleKeys(event: KeyboardEvent): void {
        const index: number = rows.findIndex(row => row.scope.id === focusable);
        const node: ScopeNode | undefined = rows[index];

        const row: HTMLElement | undefined = event.target instanceof HTMLElement ? event.target : undefined;

        // Keys pressed on the action button inside a row belong to that button.
        if (node === undefined || event.ctrlKey || event.metaKey || event.altKey || row?.role !== "treeitem") {
            return;
        }

        const open: boolean = !closed.has(node.scope.id);
        const branch: boolean = node.children.length > 0 && !flat;

        switch (event.key) {
            case "Enter":
            case " ":
                row.querySelector("a")?.click();

                break;
            case "ArrowDown":
                focusRow(rows[index + 1]);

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
                if (branch && !open) {
                    toggle(node.scope.id);
                } else if (branch) {
                    focusRow(node.children[0]);
                }

                break;
            case "ArrowLeft":
                if (branch && open && node.depth > 0) {
                    toggle(node.scope.id);
                } else {
                    focusRow(node.parent);
                }

                break;
            default:
                if (event.key.length !== 1) {
                    return;
                }

                focusRow([...rows.slice(index + 1), ...rows.slice(0, index)]
                    .find(row => row.scope.name.toLowerCase().startsWith(event.key.toLowerCase())));
        }

        event.preventDefault();
    }

    function openFirst(event: KeyboardEvent): void {
        const first: ScopeNode | undefined = rows[0];

        if (event.key === "Enter" && flat && first !== undefined) {
            void navigate({
                to: "/$workspace/scopes/$scopeId/$view",
                params: {workspace: slug, scopeId: first.scope.id, view: "state"},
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
            <div className="flex items-center gap-1 px-2.5 pb-2">
                <label className="flex h-8 min-w-0 flex-1 items-center gap-2 rounded-sm bg-sunk px-2 inset-ring inset-ring-rule focus-within:inset-ring-2 focus-within:inset-ring-here pointer-coarse:h-10">
                    <Icon name="search" className="text-ink-mute" />
                    <span className="sr-only">Find an application or group</span>
                    <input
                        type="search"
                        value={filter}
                        placeholder="Find application"
                        onChange={event => setFilterText(event.target.value)}
                        onKeyDown={openFirst}
                        className="min-w-0 flex-1 bg-transparent outline-none placeholder:text-ink-mute"
                    />
                </label>
                {can("scope.manage") && (
                    <Menu trigger={<Button tone="quiet" icon="add" aria-label="Add to the workspace" />}>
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
                {rows.map(node => (
                    <ScopeRow
                        key={node.scope.id}
                        node={node}
                        view={view}
                        flat={flat}
                        tone={closed.has(node.scope.id) || node.children.length === 0 || flat
                            ? tones.get(node.scope.id)
                            : undefined}
                        selected={node.scope.id === scopeId}
                        focusable={node.scope.id === focusable}
                        expanded={node.children.length === 0 || flat ? undefined : !closed.has(node.scope.id)}
                        onToggle={() => toggle(node.scope.id)}
                        onOpen={() => {
                            setCursorId(node.scope.id);

                            onOpen?.();
                        }}
                        onIntend={setScopeIntent}
                    />
                ))}
                {rows.length === 0 && <p className="px-3.5 py-2 text-ink-mute">No match for “{filter.trim()}”.</p>}
            </div>
            {intent !== undefined && <ScopeDialog intent={intent} onClose={() => setScopeIntent(undefined)} />}
        </div>
    );
}
