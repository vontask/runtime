import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {grantsQuery, membersQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input} from "@/ui/field";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {GrantDialog, type GrantSubject} from "./grant-dialog";
import {GrantList} from "./grant-list";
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
            <Section
                title="Members"
                note="A grant gives a role on one scope and everything below it, in every environment or in one."
                actions={can("access.manage") && (
                    <Button tone="primary" icon="add" onClick={() => setMemberOpen(true)}>Add member</Button>
                )}
            >
                <ul className="border-t border-edge">
                    {members.data.map(member => (
                        <li
                            key={member.userId}
                            className="grid gap-x-8 gap-y-2 border-b border-rule py-3.5 lg:grid-cols-[16rem_minmax(0,1fr)_auto]"
                        >
                            <div className="min-w-0">
                                <p className="font-semibold">
                                    {member.name}
                                    {member.userId === principal.id && <span className="font-normal text-ink-mute"> (you)</span>}
                                </p>
                                <p className="truncate text-note text-ink-mute">{member.email}</p>
                            </div>
                            <GrantList
                                grants={grants.data.filter(({subject}) => subject.kind === "user"
                                    && subject.id === member.userId)}
                            />
                            <div className="flex items-start gap-1 lg:min-w-36">
                                <Button
                                    small
                                    onClick={() => setGrantSubject({
                                        kind: "user",
                                        id: member.userId,
                                        name: member.name,
                                    })}
                                >
                                    Grant access
                                </Button>
                                {can("access.manage") && member.userId !== principal.id && (
                                    <Button
                                        small
                                        tone="quiet"
                                        icon="remove"
                                        aria-label={`Remove ${member.name}`}
                                        onClick={() => setRemovedMember(member)}
                                    />
                                )}
                            </div>
                        </li>
                    ))}
                </ul>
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
            </Section>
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
                    They lose every grant in {name}. Their account remains, and the activity log keeps what they did.
                </p>
            </Form>
        </Dialog>
    );
}
