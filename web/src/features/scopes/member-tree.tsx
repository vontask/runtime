import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useMemo, useState} from "react";
import type {ReactElement} from "react";

import {listApplications, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {instancesQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {TallyMark} from "@/features/fleet/fleet-table";
import {countNoun} from "@/features/groups/group-text";
import {DataTable, type Column} from "@/ui/data-table";
import {Icon} from "@/ui/icon";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {ScopeDialogs, ScopeItems, type ScopeAction} from "./scope-actions";

type Target = Schema<"Target">;
type Instance = Schema<"Instance">;

/** A list with fewer entries than this needs no search. */
const SEARCH_FLOOR = 8;

/** A list with more entries than this starts with its nested groups closed. */
const OPEN_LIMIT = 40;

interface TreeRow {
    readonly node: ScopeNode;
    /** How far the row is below the group whose page this is. */
    readonly level: number;
    readonly opened: boolean;
}

function matchName({scope}: ScopeNode, words: readonly string[]): boolean {
    const name: string = scope.name.toLowerCase();

    return words.every(word => name.includes(word));
}

/** Whether a search finds something, or anything inside it. */
function reachesMatch(node: ScopeNode, words: readonly string[]): boolean {
    return matchName(node, words) || node.children.some(child => reachesMatch(child, words));
}

function countNodes(nodes: readonly ScopeNode[]): number {
    return nodes.reduce((total, node) => total + 1 + countNodes(node.children), 0);
}

function indexPlaces<Placed extends Pick<Target, "applicationId" | "environmentId">>(
    items: readonly Placed[],
): ReadonlyMap<string, readonly Placed[]> {
    return Map.groupBy(items, ({applicationId, environmentId}) => `${applicationId}/${environmentId}`);
}

interface TreeProps {
    readonly node: ScopeNode;
    readonly targets: readonly Target[];
}

/** Everything that lives in a group, with its nested groups, and how it runs in each environment. */
export function MemberTree({node, targets}: TreeProps): ReactElement {
    const {id, environments, environment, holds} = useWorkspace();
    const [search, setSearchText] = useState("");
    const [toggled, setToggledIds] = useState<ReadonlySet<string>>(new Set());
    const [action, setAction] = useState<ScopeAction>();
    const shown: readonly Environment[] = environment === undefined ? environments : [environment];

    const {data} = useQuery({
        ...instancesQuery(id, {environmentId: environment?.id}),
        enabled: holds("instance.read"),
    });

    const placed: ReadonlyMap<string, readonly Target[]> = useMemo(() => indexPlaces(targets), [targets]);
    const running: ReadonlyMap<string, readonly Instance[]> = useMemo(() => indexPlaces(data ?? []), [data]);
    const words: readonly string[] = search.toLowerCase().split(/\s+/).filter(word => word !== "");
    const count: number = useMemo(() => countNodes(node.children), [node]);

    /** A match keeps everything it holds in view, because the group itself was asked for. */
    function listRows(nodes: readonly ScopeNode[], level: number, inside: boolean): readonly TreeRow[] {
        return nodes
            .filter(child => inside || reachesMatch(child, words))
            .flatMap(child => {
                const opened: boolean = words.length > 0 || (count <= OPEN_LIMIT) !== toggled.has(child.scope.id);
                const rest = opened ? listRows(child.children, level + 1, inside || matchName(child, words)) : [];

                return [{node: child, level, opened}, ...rest];
            });
    }

    function toggle(scopeId: string): void {
        const next = new Set(toggled);

        if (!next.delete(scopeId)) {
            next.add(scopeId);
        }

        setToggledIds(next);
    }

    const rows: readonly TreeRow[] = listRows(node.children, 0, words.length === 0);
    const nested: boolean = words.length === 0 && node.children.some(child => child.children.length > 0);

    const columns: readonly Column<TreeRow>[] = [
        {
            key: "name",
            label: "Name",
            render: row => (
                <MemberName
                    row={row}
                    nested={nested}
                    fixed={words.length > 0}
                    onToggle={() => toggle(row.node.scope.id)}
                />
            ),
        },
        ...shown.map(({id: environmentId, name}) => ({
            key: environmentId,
            label: name,
            render: ({node: member}: TreeRow) => {
                const keys: readonly string[] = listApplications(member)
                    .map(({scope}) => `${scope.id}/${environmentId}`);

                const own: readonly Target[] = keys.flatMap(key => placed.get(key) ?? []);

                return (
                    <span data-vacant={own.length === 0 || undefined}>
                        <TallyMark targets={own} instances={keys.flatMap(key => running.get(key) ?? [])} />
                    </span>
                );
            },
        })),
    ];

    return (
        <>
            {count > SEARCH_FLOOR && (
                <Toolbar label="Filter">
                    <SearchField
                        label="Search applications and groups"
                        placeholder="Search applications and groups"
                        className="w-72"
                        value={search}
                        onChange={setSearchText}
                    />
                </Toolbar>
            )}
            {rows.length === 0
                ? <p className="py-3 text-ink-mute">No application or group matches “{search.trim()}”.</p>
                : (
                    // A phone names every column in every row, so it leaves out the environments that are not in use.
                    <div className="max-sm:[&_td:has([data-vacant])]:hidden">
                        <DataTable
                            label="Applications and groups"
                            rows={rows}
                            columns={columns}
                            identify={row => row.node.scope.id}
                            describe={row => row.node.scope.name}
                            menu={row => <ScopeItems node={row.node} onIntend={setAction} />}
                        />
                    </div>
                )}
            {action !== undefined && (
                <ScopeDialogs action={action} onIntend={setAction} onClose={() => setAction(undefined)} />
            )}
        </>
    );
}

interface NameProps {
    readonly row: TreeRow;
    /** Whether any row has contents to show or hide, which needs room before every name. */
    readonly nested: boolean;
    /** A search keeps every group open. */
    readonly fixed: boolean;
    readonly onToggle: () => void;
}

const INDENTS = ["", "pl-6", "pl-12", "pl-18", "pl-24"] as const;

function MemberName({row: {node, level, opened}, nested, fixed, onToggle}: NameProps): ReactElement {
    const {slug} = useWorkspace();
    const {scope, children} = node;
    const group: boolean = scope.kind === "group";

    return (
        <span className={`flex items-center gap-2 ${INDENTS[Math.min(level, INDENTS.length - 1)] ?? ""}`}>
            {nested && !(group && children.length > 0) && (
                <span aria-hidden="true" className="-ml-1 w-6 shrink-0" />
            )}
            {group && children.length > 0 && !fixed && (
                <button
                    type="button"
                    aria-expanded={opened}
                    aria-label={`Contents of ${scope.name}`}
                    onClick={onToggle}
                    className="-ml-1 flex size-6 shrink-0 items-center justify-center rounded-xs text-ink-mute hover:bg-hover hover:text-ink"
                >
                    <Icon name={opened ? "down" : "right"} size={12} />
                </button>
            )}
            <Icon name={group ? "group" : "application"} className="shrink-0 text-ink-mute" />
            <Link
                to="/$workspace/scopes/$scopeId/$view"
                params={{workspace: slug, scopeId: scope.id, view: "state"}}
                search={previous => ({env: previous.env})}
                data-resource
                className="font-medium break-words decoration-edge underline-offset-3 hover:underline"
            >
                {scope.name}
            </Link>
            {group && !opened && (
                <span className="text-note text-ink-mute">
                    {countNoun(listApplications(node).length, "application")}
                </span>
            )}
        </span>
    );
}
