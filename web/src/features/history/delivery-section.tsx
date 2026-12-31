import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {destinationsQuery, type Chain} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";

type Destination = Schema<"Destination">;

type State = Schema<"DestinationState">;

type Action = "enable" | "disable" | "delete";

interface Task {
    readonly action: Action;
    readonly destination: Destination;
}

interface SectionProps {
    readonly chain: Chain;
}

const DELIVERY_PERIOD = 15_000;

const STATES: Readonly<Record<State, {readonly tone: StatusTone; readonly label: string}>> = {
    current: {tone: "settled", label: "Up to date"},
    pending: {tone: "moving", label: "Delivering"},
    failing: {tone: "failed", label: "Failing"},
    disabled: {tone: "idle", label: "Switched off"},
};

/** Where the records of one log are sent. */
export function DeliverySection({chain}: SectionProps): ReactElement {
    const {can} = useWorkspace();
    const {data, error, refetch} = useQuery({...destinationsQuery(chain), refetchInterval: DELIVERY_PERIOD});
    const [adding, setDestinationOpen] = useState(false);
    const [pending, setPendingTask] = useState<Task>();
    const editable: boolean = chain === undefined || can("policy.manage");

    const add: ReactElement | undefined = editable
        ? <Button icon="add" onClick={() => setDestinationOpen(true)}>Add destination</Button>
        : undefined;

    return (
        <Section
            title="Delivery"
            note="Sealed records are sent to other systems, in order and at least once. A failure delays delivery and
                never blocks the actions being recorded."
            actions={data !== undefined && data.items.length > 0 && add}
        >
            {error !== null && <Failure error={error} subject="the delivery destinations" retry={refetch} />}
            {data === undefined && error === null && <Pending rows={2} />}
            {data?.items.length === 0 && (
                <Empty title="No destinations" action={add}>
                    An HTTPS endpoint can keep a copy of the records somewhere Runtime's administrators cannot change.
                </Empty>
            )}
            {data !== undefined && data.items.length > 0 && (
                <ul className="border-t border-edge">
                    {data.items.map(destination => (
                        <DestinationRow
                            key={destination.id}
                            destination={destination}
                            editable={editable && destination.kind === "https"}
                            onTask={action => setPendingTask({action, destination})}
                        />
                    ))}
                </ul>
            )}
            {adding && <AddDialog chain={chain} onClose={() => setDestinationOpen(false)} />}
            {pending !== undefined && (
                <TaskDialog chain={chain} task={pending} onClose={() => setPendingTask(undefined)} />
            )}
        </Section>
    );
}

interface RowProps {
    readonly destination: Destination;
    readonly editable: boolean;
    readonly onTask: (action: Action) => void;
}

function DestinationRow({destination, editable, onTask}: RowProps): ReactElement {
    const {name, url, kind, enabled, state, pendingRecords, deliveredAt, failingSince, code, status} = destination;
    const {tone, label} = STATES[state];
    const {nextAttemptAt, authenticated} = destination;

    return (
        <li className="grid gap-x-8 gap-y-2 border-b border-rule py-3.5 lg:grid-cols-[minmax(0,1fr)_auto]">
            <div className="min-w-0">
                <p className="flex flex-wrap items-center gap-x-3">
                    <span className="font-semibold break-words">{name}</span>
                    <Status tone={tone}>{label}</Status>
                </p>
                <p className="text-note break-all text-ink-mute">
                    {kind === "stream" ? "The operator's stream, set in the server's settings" : url}
                    {authenticated && ", with a credential"}
                </p>
                <p className="text-note text-ink-mute">
                    {pendingRecords === 0
                        ? "No records waiting"
                        : `${pendingRecords.toLocaleString("en-AU")} waiting`}
                    {deliveredAt !== undefined && <>, last delivered <Moment at={deliveredAt} /></>}
                </p>
                {state === "failing" && (
                    <p className="text-note break-words text-fail">
                        {failingSince !== undefined && <>Failing since <Moment at={failingSince} />. </>}
                        {code !== undefined && <code className="font-mono">{code}</code>}
                        {status !== undefined && `, HTTP ${status}`}
                        {nextAttemptAt !== undefined && <>. Next attempt <Moment at={nextAttemptAt} /></>}
                    </p>
                )}
            </div>
            {editable && (
                <div className="flex flex-wrap items-start gap-1">
                    <Button
                        small
                        aria-label={`${enabled ? "Switch off" : "Switch on"} ${name}`}
                        onClick={() => onTask(enabled ? "disable" : "enable")}
                    >
                        {enabled ? "Switch off" : "Switch on"}
                    </Button>
                    <Button small tone="quiet" aria-label={`Delete ${name}`} onClick={() => onTask("delete")}>
                        Delete
                    </Button>
                </div>
            )}
        </li>
    );
}

interface AddProps extends SectionProps {
    readonly onClose: () => void;
}

function AddDialog({chain, onClose}: AddProps): ReactElement {
    const [name, setDestinationName] = useState("");
    const [address, setEndpointAddress] = useState("");
    const [credential, setBearerToken] = useState("");
    const [refusal, setPolicyRefusal] = useState<unknown>();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: (enabled: boolean) => {
            const body: Schema<"DestinationCreate"> = {
                name: name.trim(),
                url: address.trim(),
                enabled,
                ...(credential === "" ? {} : {credential}),
            };

            return chain === undefined
                ? unwrap(api.POST("/audit/destinations", {body}))
                : unwrap(api.POST("/workspaces/{workspaceId}/audit/destinations", {
                    params: {path: {workspaceId: chain}},
                    body,
                }));
        },
        gcTime: 0,
        onError: error => {
            if (needsApproval(error)) {
                setPolicyRefusal(error);
            }
        },
        onSuccess: async (created, enabled) => {
            await client.invalidateQueries({queryKey: destinationsQuery(chain).queryKey});

            // A destination left off still needs the proposal that switches it on, so the dialog stays.
            if (enabled) {
                announce(`${created.name} added`);

                onClose();
            }
        },
    });

    const governed: boolean = needsApproval(refusal);
    const created: Destination | undefined = governed ? mutation.data : undefined;

    if (created !== undefined) {
        return (
            <ProposeDialog
                subject={{
                    kind: "change",
                    change: {action: "destination.update", resourceId: created.id, enabled: true},
                }}
                refusal={needsApproval(refusal) ? refusal : undefined}
                note={`${created.name} is saved and stays switched off until this is approved and applied.`}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title="Add destination" onClose={onClose}>
            <Form
                action={governed ? "Add switched off" : "Add destination"}
                busy={mutation.isPending}
                blocked={name.trim() === "" || address.trim() === ""}
                error={needsApproval(mutation.error) ? null : mutation.error}
                onSubmit={() => mutation.mutate(!governed)}
                onCancel={onClose}
            >
                {governed && (
                    <Callout tone="warning">
                        A policy requires approval before records go somewhere new. Add the destination switched off,
                        then submit a proposal to switch it on.
                    </Callout>
                )}
                <Field label="Name">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setDestinationName(event.target.value)}
                        />
                    )}
                </Field>
                <Field
                    label="Endpoint"
                    hint="An HTTPS address without a user, query, or fragment. It cannot be changed later."
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            type="url"
                            maxLength={2000}
                            value={address}
                            onChange={event => setEndpointAddress(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Credential (optional)" hint="Sent as a bearer token and never shown again.">
                    {links => (
                        <Input
                            {...links}
                            type="password"
                            autoComplete="new-password"
                            maxLength={8192}
                            value={credential}
                            onChange={event => setBearerToken(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface TaskProps extends SectionProps {
    readonly task: Task;
    readonly onClose: () => void;
}

const TASKS: Readonly<Record<Action, {readonly verb: string; readonly past: string}>> = {
    enable: {verb: "Switch on", past: "switched on"},
    disable: {verb: "Switch off", past: "switched off"},
    delete: {verb: "Delete", past: "deleted"},
};

function TaskDialog({chain, task, onClose}: TaskProps): ReactElement {
    const {action, destination} = task;
    const {verb, past} = TASKS[action];
    const destinationId: string = destination.id;
    const client = useQueryClient();
    const announce = useToast();
    const body = {enabled: action === "enable"};

    const mutation = useMutation({
        mutationFn: () => {
            if (chain === undefined) {
                const path = {destinationId};

                return action === "delete"
                    ? settle(api.DELETE("/audit/destinations/{destinationId}", {params: {path}}))
                    : settle(api.PATCH("/audit/destinations/{destinationId}", {params: {path}, body}));
            }

            const path = {workspaceId: chain, destinationId};

            return action === "delete"
                ? settle(api.DELETE("/workspaces/{workspaceId}/audit/destinations/{destinationId}", {params: {path}}))
                : settle(api.PATCH("/workspaces/{workspaceId}/audit/destinations/{destinationId}", {
                    params: {path},
                    body,
                }));
        },
        onSuccess: async () => {
            announce(`${destination.name} ${past}`);

            onClose();

            await client.invalidateQueries({queryKey: destinationsQuery(chain).queryKey});
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{
                    kind: "change",
                    change: action === "delete"
                        ? {action: "destination.delete", resourceId: destinationId}
                        : {action: "destination.update", resourceId: destinationId, ...body},
                }}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`${verb} ${destination.name}?`} onClose={onClose}>
            <Form
                action={verb}
                tone={action === "enable" ? "primary" : "danger"}
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {action === "enable" && "Delivery continues from the last record the endpoint accepted."}
                    {action !== "enable" && "Retention may then remove records that this destination never received."}
                    {action === "delete" && " Runtime forgets the endpoint and its credential."}
                </p>
            </Form>
        </Dialog>
    );
}
