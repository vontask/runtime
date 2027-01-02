import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {agentsQuery, instanceMigrationsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {explainCode} from "@/features/transfers/transfer-text";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, CodeNote, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";

type Instance = Schema<"Instance">;

type Migration = Schema<"InstanceMigration">;
type MigrationKind = Schema<"InstanceMigrationKind">;

const MIGRATION_LABELS: Readonly<Record<Schema<"InstanceMigrationState">, readonly [string, StatusTone]>> = {
    reserving: ["Reserving space", "moving"],
    stopping: ["Stopping the instance", "moving"],
    copying: ["Copying data", "moving"],
    settling: ["Finishing the copy", "moving"],
    switching: ["Switching machines", "moving"],
    starting: ["Starting there", "moving"],
    started: ["Running there, waiting to be accepted", "waiting"],
    accepted: ["Complete", "settled"],
    failed: ["Failed", "failed"],
    cancelled: ["Cancelled", "idle"],
};

/** Where the instance runs, and how it got there. */
export function MigrationSection({instance}: {readonly instance: Instance}): ReactElement {
    const {id, can, holds} = useWorkspace();
    const {data, error, refetch} = useQuery(instanceMigrationsQuery(id, instance.id));
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const [choosing, setChoosing] = useState<MigrationKind>();
    const place = {scopeId: instance.applicationId, environmentId: instance.environmentId};
    const allowed: boolean = can("instance.control", place) && can("file.write", place);
    const migrations: readonly Migration[] = data ?? [];
    const names = new Map((agents.data ?? []).map(agent => [agent.id, agent.name]));

    return (
        <Section
            title="Machine"
            note="Moving stops the instance, copies its data, and starts it on another machine. A clone is a second
                instance with a copy of the data, and this one keeps running."
            actions={allowed && instance.agentId !== undefined && !instance.desired.removed
                ? (
                    <>
                        <Button small onClick={() => setChoosing("relocate")}>
                            Move to another machine
                        </Button>
                        <Button small onClick={() => setChoosing("clone")}>Clone</Button>
                    </>
                )
                : undefined}
        >
            {error !== null && data === undefined && (
                <Failure error={error} subject="the moves of this instance" retry={refetch} />
            )}
            {data === undefined && error === null && <Pending rows={1} />}
            {data !== undefined && migrations.length === 0 && (
                <p className="py-2 text-ink-mute">
                    {instance.agentId === undefined
                        ? "It has no machine yet."
                        : `Runs on ${names.get(instance.agentId) ?? "a machine you cannot see"}.`} It has never
                    been moved or cloned.
                </p>
            )}
            {migrations.length > 0 && (
                <Ledger
                    label="Moves and clones"
                    columns={["Kind", "State", "From", "To", "Updated", ""]}
                >
                    {migrations.map(item => {
                        const [label, tone] = MIGRATION_LABELS[item.state];
                        const source: string = names.get(item.sourceAgentId) ?? "the former machine";
                        const target: string = names.get(item.targetAgentId) ?? "the new machine";

                        const movable: boolean = allowed
                            && ["reserving", "stopping", "copying", "settling"].includes(item.state);

                        const acceptable: boolean = allowed && item.kind === "relocate" && item.state === "started";

                        return (
                            <tr key={item.id}>
                                <Cell>{item.kind === "relocate" ? "Move" : "Clone"}</Cell>
                                <Cell label="State">
                                    <Status wrapping tone={tone}>{label}</Status>
                                    {item.code !== undefined && (
                                        <span className="block text-note text-ink-mute">
                                            {explainCode(item.code) ?? <CodeNote code={item.code} />}
                                        </span>
                                    )}
                                </Cell>
                                <Cell label="From">
                                    {names.get(item.sourceAgentId)
                                        ?? <span className="font-mono text-code">{item.sourceAgentId}</span>}
                                </Cell>
                                <Cell label="To">
                                    {names.get(item.targetAgentId)
                                        ?? <span className="font-mono text-code">{item.targetAgentId}</span>}
                                </Cell>
                                <Cell label="Updated"><Moment at={item.updatedAt} /></Cell>
                                <Cell>
                                    <span className="flex justify-end gap-1">
                                        {acceptable && (
                                            <MigrationAction
                                                item={item}
                                                action="accept"
                                                source={source}
                                                target={target}
                                            />
                                        )}
                                        {movable && (
                                            <MigrationAction
                                                item={item}
                                                action="cancel"
                                                source={source}
                                                target={target}
                                            />
                                        )}
                                    </span>
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            {choosing !== undefined && (
                <MigrationDialog
                    instance={instance}
                    kind={choosing}
                    onClose={() => setChoosing(undefined)}
                />
            )}
        </Section>
    );
}

interface MigrationActionProps {
    readonly item: Migration;
    readonly action: "accept" | "cancel";
    readonly source: string;
    readonly target: string;
}

function MigrationAction({item, action, source, target}: MigrationActionProps): ReactElement {
    const {id} = useWorkspace();
    const [confirming, setDialogOpen] = useState(false);
    const client = useQueryClient();
    const announce = useToast();
    const accepting: boolean = action === "accept";
    const noun: string = item.kind === "relocate" ? "move" : "clone";
    const label: string = accepting ? "Accept move" : `Cancel ${noun}`;

    const mutation = useMutation({
        mutationFn: () => unwrap(accepting
            ? api.POST("/workspaces/{workspaceId}/instance-migrations/{migrationId}/accept", {
                params: {path: {workspaceId: id, migrationId: item.id}},
            })
            : api.POST("/workspaces/{workspaceId}/instance-migrations/{migrationId}/cancel", {
                params: {path: {workspaceId: id, migrationId: item.id}},
            })),
        onSuccess: () => {
            announce(accepting ? "Move accepted" : `${noun === "move" ? "Move" : "Clone"} cancelled`);
            setDialogOpen(false);
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "retained"]}),
        ]),
    });

    return (
        <>
            <Button small tone={accepting ? "plain" : "quiet"} onClick={() => setDialogOpen(true)}>{label}</Button>
            {confirming && (
                <Dialog open title={`${label}?`} onClose={() => setDialogOpen(false)}>
                    <Form
                        action={label}
                        tone={accepting ? "primary" : "danger"}
                        busy={mutation.isPending}
                        error={mutation.error}
                        onSubmit={() => mutation.mutate()}
                        onCancel={() => setDialogOpen(false)}
                    >
                        <p>
                            {accepting
                                ? `Check that the instance works on ${target} first. Its former files and volumes stay
                                    on ${source} as retained data, and a retention rule may delete them later.`
                                : `The data that was copied to ${target} is not used, and nothing on ${source} is
                                    deleted.`}
                        </p>
                    </Form>
                </Dialog>
            )}
        </>
    );
}

interface MigrationDialogProps {
    readonly instance: Instance;
    readonly kind: MigrationKind;
    readonly onClose: () => void;
}

function MigrationDialog({instance, kind, onClose}: MigrationDialogProps): ReactElement {
    const {id, holds} = useWorkspace();
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const [agent, setAgent] = useState("");
    const [name, setName] = useState(`${instance.name}-clone`);
    const client = useQueryClient();
    const announce = useToast();
    const options = (agents.data ?? []).filter(item => kind === "clone" || item.id !== instance.agentId);

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/instance-migrations", {
            params: {path: {workspaceId: id}},
            body: {
                kind,
                instanceId: instance.id,
                targetAgentId: agent,
                ...(kind === "clone" && name.trim() !== "" ? {name: name.trim()} : {}),
            },
        })),
        onSuccess: () => {
            announce(kind === "relocate" ? "Move requested" : "Clone requested");
            onClose();
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "target"]}),
        ]),
    });

    return (
        <Dialog
            open
            title={kind === "relocate" ? `Move ${instance.name}` : `Clone ${instance.name}`}
            onClose={onClose}
        >
            <Form
                action={kind === "relocate" ? "Move" : "Clone"}
                busy={mutation.isPending}
                blocked={agent === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Machine">
                    {links => (
                        <Select
                            {...links}
                            value={agent}
                            onChange={event => setAgent(event.target.value)}
                        >
                            <option value="">Choose a machine</option>
                            {options.map(item => (
                                <option key={item.id} value={item.id}>{item.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                {kind === "clone" && (
                    <Field label="Name of the clone" hint="It joins the application beside this instance.">
                        {links => (
                            <Input {...links} value={name} onChange={event => setName(event.target.value)} />
                        )}
                    </Field>
                )}
                {kind === "relocate" && (
                    <Callout>
                        The instance stops while its data is copied, and starts on the other machine once the copy is
                        verified. The former files and volumes stay where they are until someone deletes them.
                    </Callout>
                )}
            </Form>
        </Dialog>
    );
}

/** A move that is under way, or that someone still has to accept, for the overview. */
export function MigrationNotice({instance}: {readonly instance: Instance}): ReactElement | null {
    const {id, slug} = useWorkspace();
    const {data} = useQuery(instanceMigrationsQuery(id, instance.id));
    const active = data?.find(({state}) => state !== "accepted" && state !== "failed" && state !== "cancelled");

    if (active === undefined || (active.kind === "clone" && active.state === "started")) {
        return null;
    }

    const [label] = MIGRATION_LABELS[active.state];

    return (
        <Callout>
            {active.state === "started"
                ? "This instance was moved and runs on its new machine. Someone still has to accept the move."
                : `This instance is being ${active.kind === "relocate" ? "moved" : "cloned"}. ${label}.`}{" "}
            <Link
                to="/$workspace/instances/$instanceId/$view/$section"
                params={{workspace: slug, instanceId: instance.id, view: "settings", section: "machine"}}
                search={previous => ({env: previous.env})}
                className="font-medium text-ink underline decoration-edge underline-offset-3"
            >
                {active.state === "started" ? "Check and accept it" : "See the move"}
            </Link>
        </Callout>
    );
}
