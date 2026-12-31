import {useQuery} from "@tanstack/react-query";
import {useMemo} from "react";

import {grantsQuery, membersQuery, policiesQuery, rolesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {findUsed, useFormer} from "@/features/scopes/former";
import {describePath} from "@/features/scopes/place-field";

import type {Directory} from "./change-text";
import type {PersonNames} from "./policy-text";

interface Lookup extends Directory {
    /** People by ID, as far as the reader may see them. */
    readonly names: PersonNames;
}

/** Resolves the IDs that proposals and policies carry. Only someone who manages access can list members. */
export function useDirectory(): Lookup {
    const {id, name, principal, holds, findScope} = useWorkspace();
    const administers: boolean = holds("access.manage");
    const members = useQuery({...membersQuery(id), enabled: administers});
    const grants = useQuery({...grantsQuery(id), enabled: administers});
    const roles = useQuery({...rolesQuery(id), enabled: administers});
    const policies = useQuery({...policiesQuery(id), enabled: holds("config.read")});

    const former = useFormer();

    return useMemo(() => {
        const names = new Map((members.data ?? []).map(member => [member.userId, member.name]));
        const subjects = new Map((grants.data ?? []).map(({subject}) => [subject.id, subject.name]));

        if (principal.kind === "user") {
            names.set(principal.id, principal.name);
        }

        return {
            names,
            nameScope: scopeId => {
                const node = scopeId === undefined ? undefined : findScope(scopeId);

                return node === undefined
                    ? former.get(scopeId ?? "")?.path
                    : describePath(node, name).replace(/^All/, "all");
            },
            nameContainer: scopeId => {
                const node = scopeId === undefined ? undefined : findScope(scopeId);

                if (node === undefined) {
                    return undefined;
                }

                return node.parent === undefined ? name : describePath(node, name);
            },
            nameSubject: subjectId => names.get(subjectId ?? "") ?? subjects.get(subjectId ?? ""),
            findUsed: scopeId => findUsed(former, known => findScope(known) !== undefined, scopeId),
            findPolicy: policyId => policies.data?.find(policy => policy.id === policyId),
            findGrant: grantId => grants.data?.find(grant => grant.id === grantId),
            findRole: roleId => roleId === undefined ? undefined : roles.data?.items.find(role => role.id === roleId),
        };
    }, [members.data, grants.data, roles.data, policies.data, principal, findScope, name, former]);
}
