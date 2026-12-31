import type {Schema} from "./client";

export type Scope = Schema<"Scope">;
export type Permission = Schema<"Permission">;

export interface ScopeNode {
    readonly scope: Scope;
    readonly parent: ScopeNode | undefined;
    readonly children: ScopeNode[];
    readonly depth: number;
}

export interface ScopeTree {
    readonly root: ScopeNode | undefined;
    readonly nodes: ReadonlyMap<string, ScopeNode>;
}

const KIND_ORDER: Readonly<Record<Schema<"ScopeKind">, number>> = {root: 0, group: 1, application: 2};

function compareNodes(left: ScopeNode, right: ScopeNode): number {
    return KIND_ORDER[left.scope.kind] - KIND_ORDER[right.scope.kind]
        || left.scope.name.localeCompare(right.scope.name, undefined, {numeric: true});
}

/** The API returns parents before children, so one pass places every scope. */
export function buildTree(scopes: readonly Scope[]): ScopeTree {
    const nodes = new Map<string, ScopeNode>();

    let root: ScopeNode | undefined;

    for (const scope of scopes) {
        const parent: ScopeNode | undefined = scope.parentId === undefined ? undefined : nodes.get(scope.parentId);
        const node: ScopeNode = {scope, parent, children: [], depth: parent === undefined ? 0 : parent.depth + 1};

        nodes.set(scope.id, node);

        parent?.children.push(node);

        if (scope.kind === "root") {
            root = node;
        }
    }

    nodes.forEach(node => node.children.sort(compareNodes));

    return {root, nodes};
}

/** The scope and its ancestors, starting at the root. */
export function traceLineage(node: ScopeNode | undefined): readonly ScopeNode[] {
    const lineage: ScopeNode[] = [];

    for (let current = node; current !== undefined; current = current.parent) {
        lineage.push(current);
    }

    return lineage.reverse();
}

export function listApplications(node: ScopeNode | undefined): readonly ScopeNode[] {
    if (node === undefined) {
        return [];
    }

    return node.scope.kind === "application" ? [node] : node.children.flatMap(listApplications);
}

/** Whether a scope or something that lives in it includes members from elsewhere. */
export function reachesIncluded(node: ScopeNode): boolean {
    return node.scope.includes || node.children.some(reachesIncluded);
}

export interface Place {
    /** Undefined asks about the workspace root. */
    readonly scopeId?: string | undefined;
    /** Undefined asks about every environment, which an environment-limited grant does not cover. */
    readonly environmentId?: string | undefined;
    /** Also asks about access to this instance alone, which can reach further than access to its application. */
    readonly instanceId?: string | undefined;
}

export type Grants = readonly Schema<"PrincipalGrant">[];

/** Decides which controls to show. The server makes the actual decision on every request. */
export function checkAccess(grants: Grants, tree: ScopeTree, permission: Permission, place: Place = {}): boolean {
    const node: ScopeNode | undefined = place.scopeId === undefined ? tree.root : tree.nodes.get(place.scopeId);
    const lineage: ReadonlySet<string> = new Set(traceLineage(node).map(ancestor => ancestor.scope.id));

    return grants.some(grant => lineage.has(grant.scopeId)
        && grant.permissions.includes(permission)
        && (grant.environmentId === undefined || grant.environmentId === place.environmentId));
}

/** What the reader may do with instances through access to those instances alone. */
export type InstanceAccess = ReadonlyMap<string, readonly Permission[]>;

export function indexAccess(grants: readonly Schema<"PrincipalInstanceGrant">[]): InstanceAccess {
    return new Map(grants.map(({instanceId, permissions}) => [instanceId, permissions]));
}

/** Whether a permission is held anywhere, which decides if a whole area is worth showing. */
export function holdsAnywhere(grants: Grants, instances: InstanceAccess, permission: Permission): boolean {
    return grants.some(grant => grant.permissions.includes(permission))
        || [...instances.values()].some(permissions => permissions.includes(permission));
}
