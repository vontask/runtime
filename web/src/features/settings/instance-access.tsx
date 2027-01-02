import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {accessRequestsQuery, instanceGrantsQuery, membersQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Select} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {readRole, RoleField} from "./role-field";
import {labelRole, nameRole} from "./roles";

type Request = Schema<"InstanceAccessRequest">;
type Choice = Schema<"InstanceAccessChoice">;

const SHOWN = 5;

/** Names what waits in a request, and counts what would make the line too long. */
function describeWaiting({applications, instances, count}: Request): string {
    const names: readonly string[] = [
        ...applications.map(({name}) => `${name} and its later instances`),
        ...instances.map(({name}) => name),
    ];

    const shown: readonly string[] = names.slice(0, SHOWN);
    const rest: number = applications.length + count - shown.length;

    return new Intl.ListFormat("en-AU").format([...shown, ...(rest > 0 ? [`${rest} more`] : [])]);
}

/** Included instances that wait before a grant covers them. The section exists only while some do. */
export function RequestSection(): ReactElement | null {
    const {id, holds} = useWorkspace();
    const requests = useInfiniteQuery({...accessRequestsQuery(id), enabled: holds("access.manage")});
    const client = useQueryClient();
    const announce = useToast();
    const items: readonly Request[] = requests.data?.pages.flatMap(page => page.items) ?? [];

    const decision = useMutation({
        mutationFn: ({choice, approved}: {readonly choice: Choice; readonly approved: boolean}) => {
            const options = {params: {path: {workspaceId: id}}, body: choice};

            return unwrap(approved
                ? api.POST("/workspaces/{workspaceId}/instance-access-requests/approve", options)
                : api.POST("/workspaces/{workspaceId}/instance-access-requests/reject", options));
        },
        onSuccess: (_, {approved}) => announce(approved ? "Access approved" : "Access rejected"),
        onError: error => !needsApproval(error) && announce(error.message, true),
        onSettled: () => Promise.all(["instance_access", "grant", "group"].map(resource =>
            client.invalidateQueries({queryKey: [id, resource]}))),
    });

    if (items.length === 0) {
        return null;
    }

    return (
        <Section
            title="Waiting for approval"
            note="These instances joined a group that somebody has access to. They stay out of reach until you decide."
            actions={items.length > 1 && (
                <Button
                    busy={decision.isPending}
                    onClick={() => decision.mutate({
                        choice: {filter: {requestedBefore: new Date().toISOString()}},
                        approved: true,
                    })}
                >
                    Approve all
                </Button>
            )}
        >
            <Ledger label="Waiting for approval" columns={["Who", "Role", "Waiting", "Since", ""]}>
                {items.map(request => {
                    const {id: requestId, grant} = request;
                    const choice: Choice = {items: [{requestId}]};

                    return (
                        <tr key={requestId}>
                            <Cell><span className="font-medium">{grant.subject.name}</span></Cell>
                            <Cell label="Role"><GrantPlace grant={grant} /></Cell>
                            <Cell label="Waiting">
                                <span className="block">{countNoun(request.count, "instance")}</span>
                                <span className="block text-note text-ink-mute">{describeWaiting(request)}</span>
                            </Cell>
                            <Cell label="Since"><Moment at={request.requestedAt} /></Cell>
                            <Cell>
                                <span className="flex gap-1.5">
                                    <Button
                                        small
                                        aria-label={`Approve the access of ${grant.subject.name}`}
                                        disabled={decision.isPending}
                                        onClick={() => decision.mutate({choice, approved: true})}
                                    >
                                        Approve
                                    </Button>
                                    <Button
                                        small
                                        tone="quiet"
                                        aria-label={`Reject the access of ${grant.subject.name}`}
                                        disabled={decision.isPending}
                                        onClick={() => decision.mutate({choice, approved: false})}
                                    >
                                        Reject
                                    </Button>
                                </span>
                            </Cell>
                        </tr>
                    );
                })}
            </Ledger>
            <More query={requests} label="Load more" />
            {needsApproval(decision.error) && decision.variables !== undefined && (
                <ProposeDialog
                    subject={{
                        kind: "change",
                        change: {action: "instance_access.approve", approval: decision.variables.choice},
                    }}
                    refusal={decision.error}
                    onClose={() => decision.reset()}
                />
            )}
        </Section>
    );
}

function GrantPlace({grant}: {readonly grant: Schema<"Grant">}): ReactElement {
    const {name, findScope} = useWorkspace();
    const {role, roleName, scopeId} = grant;
    const scope = findScope(scopeId)?.scope;

    return (
        <>
            {labelRole(role, roleName)} on{" "}
            {scope === undefined ? "a group you cannot see" : scope.kind === "root" ? name : scope.name}
        </>
    );
}

/** Grants that cover one instance and nothing else. The section exists only while there are some. */
export function InstanceSection(): ReactElement | null {
    const {id, slug, holds} = useWorkspace();
    const grants = useInfiniteQuery({...instanceGrantsQuery(id), enabled: holds("access.manage")});
    const client = useQueryClient();
    const announce = useToast();
    const [revoked, setRevokedGrant] = useState<Schema<"InstanceGrant">>();
    const items: readonly Schema<"InstanceGrant">[] = grants.data?.pages.flatMap(page => page.items) ?? [];

    const removal = useMutation({
        mutationFn: (instanceGrantId: string) => settle(api.DELETE(
            "/workspaces/{workspaceId}/instance-grants/{instanceGrantId}",
            {params: {path: {workspaceId: id, instanceGrantId}}},
        )),
        onSuccess: () => setRevokedGrant(undefined),
        onError: error => !needsApproval(error) && announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "instance_grant"]}),
    });

    if (items.length === 0) {
        return null;
    }

    return (
        <Section
            title="Access to single instances"
            note="What a role allows on one instance, without the settings of its application."
        >
            <Ledger label="Access to single instances" columns={["Who", "Role", "Instance", ""]}>
                {items.map(item => {
                    const {id: grantId, subject, role, roleName, instance, warnings} = item;

                    return (
                        <tr key={grantId}>
                            <Cell><span className="font-medium">{subject.name}</span></Cell>
                            <Cell label="Role">
                                {labelRole(role, roleName)}
                                {warnings?.map(({permission, message}) => <p key={permission}>{message}</p>)}
                            </Cell>
                            <Cell label="Instance">
                                <Link
                                    to="/$workspace/instances/$instanceId"
                                    params={{workspace: slug, instanceId: instance.instanceId}}
                                    className="decoration-edge underline-offset-3 hover:underline"
                                >
                                    {instance.name}
                                </Link>
                            </Cell>
                            <Cell>
                                <Button
                                    small
                                    tone="quiet"
                                    icon="close"
                                    aria-label={`Remove the access of ${subject.name} to ${instance.name}`}
                                    disabled={removal.isPending}
                                    onClick={() => setRevokedGrant(item)}
                                />
                            </Cell>
                        </tr>
                    );
                })}
            </Ledger>
            <More query={grants} label="Load more" />
            {revoked !== undefined && !needsApproval(removal.error) && (
                <Dialog
                    open
                    title={`Remove ${revoked.subject.name} from ${revoked.instance.name}?`}
                    onClose={() => setRevokedGrant(undefined)}
                >
                    <Form
                        action="Remove access"
                        tone="danger"
                        busy={removal.isPending}
                        error={removal.error}
                        onSubmit={() => removal.mutate(revoked.id)}
                        onCancel={() => setRevokedGrant(undefined)}
                    >
                        <p>They can no longer use this instance through this role. Other roles still apply.</p>
                    </Form>
                </Dialog>
            )}
            {needsApproval(removal.error) && removal.variables !== undefined && (
                <ProposeDialog
                    subject={{kind: "change", change: {action: "instance_grant.delete", resourceId: removal.variables}}}
                    refusal={removal.error}
                    onClose={() => {
                        removal.reset();
                        setRevokedGrant(undefined);
                    }}
                />
            )}
        </Section>
    );
}

interface DialogProps {
    readonly instance: {readonly id: string; readonly name: string};
    readonly onClose: () => void;
}

/** Gives a member a role on one instance and nothing else. */
export function AccessDialog({instance, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const members = useQuery(membersQuery(id));
    const [person, setMemberId] = useState("");
    const [role, setGrantRole] = useState("viewer");
    const client = useQueryClient();
    const announce = useToast();

    const instanceGrant: Schema<"InstanceGrantCreate"> = {
        instanceId: instance.id,
        subjectKind: "user",
        subjectId: person,
        ...readRole(role),
    };

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/instance-grants", {
            params: {path: {workspaceId: id}},
            body: instanceGrant,
        })),
        onSuccess: async grant => {
            await client.invalidateQueries({queryKey: [id, "instance_grant"]});

            announce(`${grant.subject.name} has ${nameRole(grant.role, grant.roleName)} access to ${instance.name}`);

            onClose();
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "instance_grant.create", instanceGrant}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog
            open
            title={`Give access to ${instance.name}`}
            summary="Only to this instance, and never to the settings of its application."
            onClose={onClose}
        >
            <Form
                action="Give access"
                busy={mutation.isPending}
                blocked={person === ""}
                error={mutation.error ?? members.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Member">
                    {links => (
                        <Select {...links} autoFocus value={person} onChange={event => setMemberId(event.target.value)}>
                            <option value="" disabled>Choose a member</option>
                            {(members.data ?? []).map(({userId, name}) => (
                                <option key={userId} value={userId}>{name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <RoleField value={role} onChange={setGrantRole} />
            </Form>
        </Dialog>
    );
}
