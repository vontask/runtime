import type {LoopPlace} from "@/api/queries";
import type {Workspace} from "@/app/workspace";

type Finder = Pick<Workspace, "findScope" | "environment">;

/** A group also covers what it includes from elsewhere, which its position in the tree does not show. */
export function locateScope(scopeId: string | undefined, {findScope, environment}: Finder): LoopPlace {
    const node = scopeId === undefined ? undefined : findScope(scopeId);
    const place: LoopPlace = environment === undefined ? {} : {environmentId: environment.id};

    if (node === undefined || node.scope.kind === "root") {
        return place;
    }

    return node.scope.kind === "group"
        ? {...place, groupId: node.scope.id}
        : {...place, scopeId: node.scope.id};
}

/** Tells an empty list apart from one that a filter emptied. */
export function isLimited({scopeId, groupId, environmentId, instanceId}: LoopPlace): boolean {
    return [scopeId, groupId, environmentId, instanceId].some(value => value !== undefined);
}
