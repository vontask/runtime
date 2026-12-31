import {useQuery} from "@tanstack/react-query";
import {useMemo} from "react";

import type {Scope} from "@/api/access";
import {formerScopesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";

/** The scopes that are archived or deleted, by ID. Their home may still be in use. */
export type FormerScopes = ReadonlyMap<string, Scope>;

const NO_SCOPES: FormerScopes = new Map();

/** Looks up scopes that ordinary lists leave out, so that history can still name them. */
export function useFormer(enabled = true): FormerScopes {
    const {id} = useWorkspace();
    const {data} = useQuery({...formerScopesQuery(id), enabled});

    return useMemo(() => data === undefined ? NO_SCOPES : new Map(data.map(scope => [scope.id, scope])), [data]);
}

/** The nearest scope that is still in use, which decides about access to a former one. */
export function findUsed(
    former: FormerScopes,
    known: (scopeId: string) => boolean,
    start: string | undefined,
): string | undefined {
    let current: string | undefined = start;

    while (current !== undefined && !known(current)) {
        current = former.get(current)?.parentId;
    }

    return current;
}

/** The archived scopes that can be restored, or are waiting for the group that they live in, by path. */
export function listArchives(former: FormerScopes): readonly Scope[] {
    return [...former.values()]
        .filter(scope => scope.deletedAt === undefined && scope.archivedWith === scope.id)
        .sort((left, right) => left.path.localeCompare(right.path, undefined, {numeric: true}));
}

/** The archived group that must be restored before a scope can be. */
export function findBlocker(former: FormerScopes, {parentId}: Scope): Scope | undefined {
    const home: Scope | undefined = parentId === undefined ? undefined : former.get(parentId);

    return home?.archivedWith === undefined ? undefined : former.get(home.archivedWith) ?? home;
}
