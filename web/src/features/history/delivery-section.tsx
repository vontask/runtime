import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {destinationsQuery, type Chain} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Choice, Field, Input, Select, type ChoiceOption} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";

type Destination = Schema<"Destination">;

type State = Schema<"DestinationState">;

type Format = Schema<"DestinationFormat">;

type Kind = "https" | "s3";

type Action = "enable" | "disable" | "delete";

interface Task {
    readonly action: Action;
    readonly destination: Destination;
}

interface SectionProps {
    readonly chain: Chain;
}

const DELIVERY_PERIOD = 15_000;

const KINDS: readonly ChoiceOption<Kind>[] = [
    {value: "https", label: "HTTPS"},
    {value: "s3", label: "S3 bucket"},
];

const FORMATS: Readonly<Record<Format, {readonly label: string; readonly hint: string}>> = {
    ndjson: {label: "Newline-delimited JSON", hint: "One record on each line, with the credential as a bearer token."},
    splunk_hec: {
        label: "Splunk HTTP Event Collector",
        hint: "Sent with a Splunk token, and counted only when the collector reports success.",
    },
    ecs: {label: "Elastic Common Schema 9.6.0", hint: "One document on each line, for Elastic ingestion over HTTPS."},
};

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
                    An HTTPS endpoint or an S3 bucket can keep a copy of the records somewhere Runtime's administrators
                    cannot change.
                </Empty>
            )}
            {data !== undefined && data.items.length > 0 && (
                <ul className="border-t border-edge">
                    {data.items.map(destination => (
                        <DestinationRow
                            key={destination.id}
                            destination={destination}
                            editable={editable && destination.kind !== "stream"}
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
    const {nextAttemptAt, authenticated, format, storage} = destination;
    const location: string = [storage?.bucket, storage?.prefix].filter(Boolean).join("/");

    return (
        <li className="grid gap-x-8 gap-y-2 border-b border-rule py-3.5 lg:grid-cols-[minmax(0,1fr)_auto]">
            <div className="min-w-0">
                <p className="flex flex-wrap items-center gap-x-3">
                    <span className="font-semibold break-words">{name}</span>
                    <Status tone={tone}>{label}</Status>
                </p>
                <p className="text-note break-all text-ink-mute">
                    {kind === "stream" ? "The operator's stream, set in the server's settings" : url}
                    {kind !== "s3" && authenticated && ", with a credential"}
                </p>
                {storage !== undefined && (
                    <p className="text-note break-all text-ink-mute">
                        Bucket <code className="font-mono">{location}</code>
                        {storage.lockDays !== undefined && `, each object locked for ${storage.lockDays} days`}
                    </p>
                )}
                {format !== "ndjson" && <p className="text-note text-ink-mute">{FORMATS[format].label}</p>}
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
    const [kind, setDestinationKind] = useState<Kind>("https");
    const [format, setRecordFormat] = useState<Format>("ndjson");
    const [storage, setBucketSettings] = useState<BucketDraft>(EMPTY_BUCKET);
    const [refusal, setPolicyRefusal] = useState<unknown>();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: (enabled: boolean) => {
            const body: Schema<"DestinationCreate"> = {
                name: name.trim(),
                url: address.trim(),
                enabled,
                ...(kind === "https" ? {format} : {kind, storage: describe(storage)}),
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

    const tokenRequired: boolean = kind === "s3" || format === "splunk_hec";

    const incomplete: boolean = (tokenRequired && credential === "") || (kind === "s3"
        && [storage.bucket, storage.region, storage.accessKeyId].some(value => value.trim() === ""));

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
        <Dialog open title="Add destination" wide={kind === "s3"} onClose={onClose}>
            <Form
                action={governed ? "Add switched off" : "Add destination"}
                busy={mutation.isPending}
                blocked={name.trim() === "" || address.trim() === "" || incomplete}
                error={needsApproval(mutation.error) ? null : mutation.error}
                onSubmit={() => mutation.mutate(!governed)}
                onCancel={onClose}
            >
                {governed && (
                    <Callout tone="warning">
                        A policy requires approval before records go somewhere new. Add the destination switched off,
                        then submit a change request to switch it on.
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
                {/* The wrapper keeps the scrolling dialog from squeezing the choice flat. */}
                <div className="grid">
                    <Choice label="Send to" value={kind} options={KINDS} onChange={setDestinationKind} />
                </div>
                <Field
                    label={kind === "s3" ? "Storage address" : "Endpoint"}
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
                {kind === "https" && (
                    <Field label="Format" hint={FORMATS[format].hint}>
                        {links => (
                            <Select
                                {...links}
                                value={format}
                                onChange={event => setRecordFormat(event.target.value as Format)}
                            >
                                {Object.entries(FORMATS).map(([value, {label}]) => (
                                    <option key={value} value={value}>{label}</option>
                                ))}
                            </Select>
                        )}
                    </Field>
                )}
                {kind === "s3" && <BucketFields draft={storage} onChange={setBucketSettings} />}
                <Field
                    label={kind === "s3"
                        ? "Secret access key"
                        : tokenRequired ? "Collector token" : "Credential (optional)"}
                    hint={kind === "s3" ? "Encrypted, and never shown again." : "Never shown again."}
                >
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

interface BucketDraft {
    readonly bucket: string;
    readonly region: string;
    readonly accessKeyId: string;
    readonly prefix: string;
    readonly pathStyle: boolean;
    readonly lockDays: string;
}

const EMPTY_BUCKET: BucketDraft = {
    bucket: "",
    region: "",
    accessKeyId: "",
    prefix: "",
    pathStyle: false,
    lockDays: "",
};

function describe(draft: BucketDraft): Schema<"DestinationStorage"> {
    return {
        bucket: draft.bucket.trim(),
        region: draft.region.trim(),
        accessKeyId: draft.accessKeyId.trim(),
        ...(draft.prefix.trim() === "" ? {} : {prefix: draft.prefix.trim()}),
        ...(draft.pathStyle ? {pathStyle: true} : {}),
        ...(draft.lockDays === "" ? {} : {lockDays: Number(draft.lockDays)}),
    };
}

interface BucketProps {
    readonly draft: BucketDraft;
    readonly onChange: (draft: BucketDraft) => void;
}

type Entry = "bucket" | "region" | "accessKeyId" | "prefix" | "lockDays";

const ENTRIES: readonly {readonly name: Entry; readonly label: string; readonly hint?: string}[] = [
    {name: "bucket", label: "Bucket"},
    {name: "region", label: "Region"},
    {name: "accessKeyId", label: "Access key ID", hint: "It needs to list, read, and write objects."},
    {name: "prefix", label: "Prefix (optional)", hint: "Objects are named by log and range of records."},
    {name: "lockDays", label: "Lock for days (optional)", hint: "Needs object lock switched on for the bucket."},
];

function BucketFields({draft, onChange}: BucketProps): ReactElement {
    return (
        <>
            <div className="grid gap-4 sm:grid-cols-2">
                {ENTRIES.map(({name, label, hint}) => (
                    <Field key={name} label={label} hint={hint}>
                        {links => (
                            <Input
                                {...links}
                                code
                                {...(name === "lockDays" ? {type: "number", min: 1, max: 36_500} : {})}
                                value={draft[name]}
                                onChange={event => onChange({...draft, [name]: event.target.value})}
                            />
                        )}
                    </Field>
                ))}
            </div>
            <Checkbox
                label="Path-style addresses"
                note="Most self-hosted storage needs this."
                checked={draft.pathStyle}
                onChange={pathStyle => onChange({...draft, pathStyle})}
            />
        </>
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
                    {action === "enable" && "Delivery continues from the last record the destination accepted."}
                    {action !== "enable" && "Retention may then remove records that this destination never received."}
                    {action === "delete" && " Runtime forgets the destination and its credential."}
                </p>
            </Form>
        </Dialog>
    );
}
