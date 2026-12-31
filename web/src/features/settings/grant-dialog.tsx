import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {reachesIncluded, type ScopeNode} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {PlaceField, type PlaceValue} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";

import {GrantEffects, type IncludedAccess} from "./grant-effects";
import {readRole, RoleField, useRoleName} from "./role-field";
import {nameRole} from "./roles";

export type GrantSubject = Schema<"Subject">;

interface DialogProps {
    readonly subject: GrantSubject;
    readonly onClose: () => void;
}

export function GrantDialog({subject, onClose}: DialogProps): ReactElement {
    const {id, tree, can, findScope} = useWorkspace();
    /** A built-in role by name, or a custom one by ID. */
    const [chosen, setGrantRole] = useState("viewer");
    const [included, setIncludedAccess] = useState<IncludedAccess>("approval");

    const [place, setGrantPlace] = useState<PlaceValue>({
        scopeId: can("access.manage") ? tree.root?.scope.id ?? "" : "",
        environmentId: undefined,
    });

    const client = useQueryClient();
    const node: ScopeNode | undefined = findScope(place.scopeId);
    const mixed: boolean = node?.scope.kind === "group" && reachesIncluded(node);
    const role: string = useRoleName(chosen);

    const grant: Schema<"GrantCreate"> = {
        subjectKind: subject.kind,
        subjectId: subject.id,
        ...readRole(chosen),
        scopeId: place.scopeId,
        ...(place.environmentId === undefined ? {} : {environmentId: place.environmentId}),
        ...(mixed ? {included} : {}),
    };

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/grants", {
            params: {path: {workspaceId: id}},
            body: grant,
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "grant"]});

            onClose();
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "grant.create", grant}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`Grant access to ${subject.name}`} onClose={onClose}>
            <Form
                action="Grant access"
                busy={mutation.isPending}
                blocked={place.scopeId === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <RoleField value={chosen} onChange={setGrantRole} />
                <PlaceField
                    value={place}
                    permission="access.manage"
                    hint={mixed ? "Covers two kinds of member, each in its own way." : "Covers everything below it."}
                    onChange={setGrantPlace}
                />
                {mixed && node !== undefined && (
                    <GrantEffects
                        value={included}
                        role={role}
                        place={node.scope.name}
                        onChange={setIncludedAccess}
                    />
                )}
            </Form>
        </Dialog>
    );
}

interface ChangeProps {
    readonly grant: Schema<"Grant">;
    readonly node: ScopeNode;
    readonly onClose: () => void;
}

/** Changes what an existing grant does with included instances. Its role and its place stay as they are. */
export function EffectDialog({grant, node, onClose}: ChangeProps): ReactElement {
    const {id} = useWorkspace();
    const {id: grantId, subject, role, roleName} = grant;
    const [included, setIncludedAccess] = useState(grant.included);
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PATCH("/workspaces/{workspaceId}/grants/{grantId}", {
            params: {path: {workspaceId: id, grantId}},
            body: {included},
        })),
        onSuccess: async () => {
            await Promise.all(["grant", "instance_access", "group"].map(resource =>
                client.invalidateQueries({queryKey: [id, resource]})));

            onClose();
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{
                    kind: "change",
                    change: {action: "grant.update", resourceId: grantId, grantUpdate: {included}},
                }}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`Access of ${subject.name} to ${node.scope.name}`} onClose={onClose}>
            <Form
                action="Save"
                busy={mutation.isPending}
                blocked={included === grant.included}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <GrantEffects
                    value={included}
                    role={nameRole(role, roleName)}
                    place={node.scope.name}
                    onChange={setIncludedAccess}
                />
            </Form>
        </Dialog>
    );
}
