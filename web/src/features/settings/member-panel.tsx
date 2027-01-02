import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {grantsQuery, membersQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {DataTable} from "@/ui/data-table";
import {Checkbox, Field, Input} from "@/ui/field";
import {Item} from "@/ui/menu";
import {Failure, Pending} from "@/ui/notice";
import {PageActions} from "@/ui/page";
import {useToast} from "@/ui/toast";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {GrantDialog, type GrantSubject} from "./grant-dialog";
import {GrantList, RemoveRoleDialog, RevokeItems} from "./grant-list";
import {InstanceSection, RequestSection} from "./instance-access";
import {MappingSection} from "./mapping-section";

type Member = Schema<"Member">;

export function MemberPanel(): ReactElement {
    const {id, principal, can} = useWorkspace();
    const members = useQuery(membersQuery(id));
    const grants = useQuery(grantsQuery(id));
    const [adding, setMemberOpen] = useState(false);
    const [granting, setGrantSubject] = useState<GrantSubject>();
    const [removing, setRemovedMember] = useState<Member>();
    const [search, setSearchText] = useState("");
    const [withdrawn, setWithdrawnGrant] = useState<Schema<"Grant">>();
    const failure: Error | null = members.error ?? grants.error;

    if (failure !== null) {
        return (
            <Failure
                error={failure}
                subject="members"
                retry={() => Promise.all([members.refetch(), grants.refetch()])}
            />
        );
    }

    if (members.data === undefined || grants.data === undefined) {
        return <Pending />;
    }

    return (
        <>
            <RequestSection />
            <>
                <PageActions>
                    {can("access.manage") && (
                        <Button tone="primary" icon="add" onClick={() => setMemberOpen(true)}>Add member</Button>
                    )}
                </PageActions>
                <Toolbar label="Members">
                    <SearchField
                        label="Find a member"
                        placeholder="Name or email"
                        value={search}
                        onChange={setSearchText}
                    />
                </Toolbar>
                <DataTable
                    label="Members"
                    rows={members.data.filter(({name, email}) =>
                        `${name} ${email}`.toLowerCase().includes(search.trim().toLowerCase()))}
                    identify={member => member.userId}
                    describe={member => member.name}
                    order="person"
                    columns={[
                        {
                            key: "person",
                            label: "Person",
                            sort: member => member.name,
                            render: member => (
                                <>
                                    <span className="font-medium">{member.name}</span>
                                    {member.userId === principal.id && <span className="text-ink-mute"> (you)</span>}
                                    <span className="block text-note break-all text-ink-mute">{member.email}</span>
                                </>
                            ),
                        },
                        {
                            key: "access",
                            label: "Access",
                            render: member => {
                                const held = grants.data.filter(({subject}) => subject.kind === "user"
                                    && subject.id === member.userId);

                                return (
                                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                                        <GrantList grants={held} />
                                        {held.length === 0 && (
                                            <Button
                                                small
                                                aria-label={`Give access to ${member.name}`}
                                                onClick={() => setGrantSubject({
                                                    kind: "user",
                                                    id: member.userId,
                                                    name: member.name,
                                                })}
                                            >
                                                Give access
                                            </Button>
                                        )}
                                    </div>
                                );
                            },
                        },
                    ]}
                    menu={member => (
                        <>
                            <Item
                                onSelect={() => setGrantSubject({kind: "user", id: member.userId, name: member.name})}
                            >
                                Give access
                            </Item>
                            <RevokeItems
                                grants={grants.data.filter(({subject}) => subject.kind === "user"
                                    && subject.id === member.userId)}
                                onRevoke={setWithdrawnGrant}
                            />
                            {can("access.manage") && member.userId !== principal.id && (
                                <Item danger icon="remove" onSelect={() => setRemovedMember(member)}>
                                    Remove from workspace
                                </Item>
                            )}
                        </>
                    )}
                />
                {withdrawn !== undefined && (
                    <RemoveRoleDialog grant={withdrawn} onClose={() => setWithdrawnGrant(undefined)} />
                )}
                {adding && (
                    <MemberDialog
                        onClose={() => setMemberOpen(false)}
                        onAdded={member => {
                            setMemberOpen(false);

                            // A new member sees nothing without a grant, so granting is the natural next step.
                            setGrantSubject({kind: "user", id: member.userId, name: member.name});
                        }}
                    />
                )}
                {granting !== undefined && (
                    <GrantDialog subject={granting} onClose={() => setGrantSubject(undefined)} />
                )}
                {removing !== undefined && (
                    <RemovalDialog member={removing} onClose={() => setRemovedMember(undefined)} />
                )}
            </>
            <InstanceSection />
            <MappingSection />
        </>
    );
}

interface MemberProps {
    readonly onClose: () => void;
    readonly onAdded: (member: Member) => void;
}

function MemberDialog({onClose, onAdded}: MemberProps): ReactElement {
    const {id} = useWorkspace();
    const [email, setEmailAddress] = useState("");
    const [fresh, setAccountNeeded] = useState(false);
    const [name, setMemberName] = useState("");
    const [password, setInitialPassword] = useState("");
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/members", {
            params: {path: {workspaceId: id}},
            body: {email: email.trim(), ...(fresh ? {name: name.trim(), password} : {})},
        })),
        onSuccess: async member => {
            await client.invalidateQueries({queryKey: [id, "member"]});

            onAdded(member);
        },
    });

    return (
        <Dialog open title="Add member" onClose={onClose}>
            <Form
                action="Add member"
                busy={mutation.isPending}
                blocked={email.trim() === "" || (fresh && (name.trim() === "" || password.length < 12))}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Email address">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            type="email"
                            maxLength={254}
                            value={email}
                            onChange={event => setEmailAddress(event.target.value)}
                        />
                    )}
                </Field>
                <Checkbox
                    label="Create an account for them"
                    note="Leave this off if they can already sign in to this Runtime."
                    checked={fresh}
                    onChange={setAccountNeeded}
                />
                {fresh && (
                    <>
                        <Field label="Name">
                            {links => (
                                <Input
                                    {...links}
                                    maxLength={100}
                                    value={name}
                                    onChange={event => setMemberName(event.target.value)}
                                />
                            )}
                        </Field>
                        <Field
                            label="Initial password"
                            hint="At least 12 characters. Ask them to change it after signing in."
                        >
                            {links => (
                                <Input
                                    {...links}
                                    type="password"
                                    autoComplete="new-password"
                                    value={password}
                                    onChange={event => setInitialPassword(event.target.value)}
                                />
                            )}
                        </Field>
                    </>
                )}
            </Form>
        </Dialog>
    );
}

interface RemovalProps {
    readonly member: Member;
    readonly onClose: () => void;
}

function RemovalDialog({member, onClose}: RemovalProps): ReactElement {
    const {id, name} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/members/{userId}", {
            params: {path: {workspaceId: id, userId: member.userId}},
        })),
        onSuccess: async () => {
            announce(`${member.name} removed`);

            onClose();

            await Promise.all([
                client.invalidateQueries({queryKey: [id, "member"]}),
                client.invalidateQueries({queryKey: [id, "grant"]}),
            ]);
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "member.delete", resourceId: member.userId}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`Remove ${member.name}?`} onClose={onClose}>
            <Form
                action="Remove"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    They lose all their access to {name}. Their account remains, and the activity log keeps what
                    they did.
                </p>
            </Form>
        </Dialog>
    );
}
