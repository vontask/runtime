import type {ScopeNode, ScopeTree} from "@/api/access";
import type {Schema} from "@/api/client";

type Member = Schema<"GroupMember">;

/** One line of the tree. Something included appears once for every group that includes it, besides its home. */
export interface TreeRow {
    /** Unique among the rows. For an ordinary entry it is the scope's ID. */
    readonly key: string;
    readonly above: string | undefined;
    readonly node: ScopeNode;
    readonly depth: number;
    /** What this entry is included by. Undefined where it lives, and beneath an included group. */
    readonly holder: ScopeNode | undefined;
    readonly home: Schema<"ScopeReference"> | undefined;
    /** Undefined for a row that has nothing beneath it. */
    readonly open: boolean | undefined;
}

export interface TreeState {
    readonly closed: ReadonlySet<string>;
    /** Keys of rows inside included groups that are open. Those start closed. */
    readonly opened: ReadonlySet<string>;
    readonly entries: ReadonlyMap<string, readonly Member[]>;
}

const SEPARATOR = "+";

/** Whether a row belongs to something included, whose state is kept apart from that of ordinary rows. */
export function isNested(key: string): boolean {
    return key.includes(SEPARATOR);
}

/** The groups whose included members a tree with these open rows shows. Each needs one request, however many it has. */
export function listWanted(tree: ScopeTree, {closed, opened}: Omit<TreeState, "entries">): readonly string[] {
    const wanted = new Set<string>();

    function visit(node: ScopeNode): void {
        if (closed.has(node.scope.id)) {
            return;
        }

        if (node.scope.includes) {
            wanted.add(node.scope.id);
        }

        node.children.forEach(visit);
    }

    if (tree.root !== undefined) {
        visit(tree.root);
    }

    for (const key of opened) {
        const id: string = key.slice(key.lastIndexOf(SEPARATOR) + 1);

        if (tree.nodes.get(id)?.scope.includes !== false) {
            wanted.add(id);
        }
    }

    return [...wanted];
}

/** Stands in for a scope that the reader sees only because a group includes it. */
function imitate({id, kind, name, path = "", expandable}: Member): ScopeNode {
    return {
        scope: {
            id,
            kind: kind === "group" ? "group" : "application",
            slug: "",
            name,
            path,
            includes: expandable && kind === "group",
            createdAt: "",
        },
        parent: undefined,
        children: [],
        depth: 1,
    };
}

export function buildRows(tree: ScopeTree, {closed, opened, entries}: TreeState): readonly TreeRow[] {
    const rows: TreeRow[] = [];

    function append(entry: Omit<TreeRow, "open">): void {
        const {node, key, depth} = entry;
        const {id, includes} = node.scope;
        const branch: boolean = node.children.length > 0 || includes;
        const open: boolean = branch && (isNested(key) ? opened.has(key) : !closed.has(id));

        const members: readonly Member[] = (includes ? entries.get(id) ?? [] : [])
            .filter(member => member.kind !== "instance");

        // A group that includes only instances has nothing to show in a tree of groups and applications.
        const hollow: boolean = node.children.length === 0 && entries.has(id) && members.length === 0;

        rows.push({...entry, open: branch && !hollow ? open : undefined});

        if (!open) {
            return;
        }

        const nested: boolean = isNested(key);

        node.children.forEach(child => append({
            key: nested ? key + SEPARATOR + child.scope.id : child.scope.id,
            above: key,
            node: child,
            depth: depth + 1,
            holder: undefined,
            home: undefined,
        }));

        members.forEach(member => append({
            key: key + SEPARATOR + member.id,
            above: key,
            node: tree.nodes.get(member.id) ?? imitate(member),
            depth: depth + 1,
            holder: member.relation === "included" ? node : undefined,
            home: member.home,
        }));
    }

    if (tree.root !== undefined) {
        append({
            key: tree.root.scope.id,
            above: undefined,
            node: tree.root,
            depth: 0,
            holder: undefined,
            home: undefined,
        });
    }

    return rows;
}

/** Ordinary rows for scopes found by a search, which shows each of them once, where it lives. */
export function listFound(nodes: readonly ScopeNode[]): readonly TreeRow[] {
    return nodes.map(node => ({
        key: node.scope.id,
        above: undefined,
        node,
        depth: 0,
        holder: undefined,
        home: undefined,
        open: undefined,
    }));
}
