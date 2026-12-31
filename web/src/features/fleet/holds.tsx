import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {holdsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

type Hold = Schema<"Hold">;
type Instance = Schema<"Instance">;

export type HoldTarget =
    | {readonly kind: "instance"; readonly id: string; readonly name: string; readonly scopeId: string;
        readonly environmentId: string}
    | {readonly kind: "scope"; readonly id: string; readonly name: string};

interface ListProps {
    readonly target: HoldTarget;
    readonly holds: readonly Hold[];
}

/** Every active hold on a target, with release controls where the reader may use them. */
export function HoldList({target, holds}: ListProps): ReactElement {
    const {id, can, findScope, holds: permission} = useWorkspace();
    const [releasing, setReleasing] = useState<string>();
    const client = useQueryClient();
    const announce = useToast();

    const release = useMutation({
        mutationFn: (holdId: string) => unwrap(api.POST("/workspaces/{workspaceId}/holds/{holdId}/release", {
            params: {path: {workspaceId: id, holdId}},
            body: {},
        })),
        onSuccess: () => announce("Hold released"),
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "hold"]}),
        ]),
    });

    function canRelease(hold: Hold): boolean {
        if (hold.scopeId !== undefined) {
            return can("instance.control", {scopeId: hold.scopeId});
        }

        if (target.kind === "scope") {
            return can("instance.control", {scopeId: target.id});
        }

        return can("instance.control", {
            scopeId: target.scopeId,
            environmentId: target.environmentId,
            instanceId: target.id,
        });
    }

    if (holds.length === 0) {
        return <p className="py-2 text-ink-mute">No administrative hold applies.</p>;
    }

    return (
        <ul className="border-t border-rule">
            {holds.map(hold => (
                <li key={hold.id} className="flex flex-wrap items-start justify-between gap-3 border-b border-rule py-2.5">
                    <div className="min-w-0">
                        <p className="flex flex-wrap items-center gap-x-3 gap-y-1">
                            <Status tone="warning">On hold</Status>
                            <span className="break-words">{hold.reason}</span>
                        </p>
                        <p className="mt-1 text-note text-ink-soft">
                            {hold.author.name} applied it <Moment at={hold.createdAt} />
                            {hold.expiresAt !== undefined && <> and it expires <Moment at={hold.expiresAt} /></>}
                            {hold.scopeId !== undefined && (
                                <>; from {findScope(hold.scopeId)?.scope.name ?? "a scope"}</>
                            )}
                            {hold.instanceId !== undefined && <>; on this instance</>}
                        </p>
                    </div>
                    {permission("instance.control") && canRelease(hold) && (
                        <Button
                            small
                            tone="quiet"
                            busy={release.isPending && releasing === hold.id}
                            onClick={() => {
                                setReleasing(hold.id);
                                release.mutate(hold.id);
                            }}
                        >
                            Release
                        </Button>
                    )}
                </li>
            ))}
        </ul>
    );
}

interface DialogProps {
    readonly target: HoldTarget;
    readonly activeHolds: readonly Hold[];
    readonly onClose: () => void;
}

/** Applies a hold to one instance or one scope, and lists the holds that already apply here. */
export function HoldDialog({target, activeHolds, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [reason, setReason] = useState("");
    const [expires, setExpires] = useState("");
    const client = useQueryClient();
    const announce = useToast();
    const expiry: number = expires === "" ? Number.NaN : Date.parse(expires);
    const expiryValid: boolean = expires === "" || !Number.isNaN(expiry);
    const blocked: boolean = reason.trim() === "" || !expiryValid;

    const apply = useMutation({
        mutationFn: () => {
            const body: Schema<"HoldCreate"> = {
                reason: reason.trim(),
                ...(target.kind === "instance" ? {instanceId: target.id} : {scopeId: target.id}),
                ...(expires === "" ? {} : {expiresAt: new Date(expires).toISOString()}),
            };

            return unwrap(api.POST("/workspaces/{workspaceId}/holds", {
                params: {path: {workspaceId: id}},
                body,
            }));
        },
        onSuccess: () => {
            announce(`Hold applied to ${target.name}`);
            onClose();
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "hold"]}),
        ]),
    });

    return (
        <Dialog open title={`Administrative hold for ${target.name}`} onClose={onClose}>
            <Form
                action="Apply hold"
                tone="danger"
                busy={apply.isPending}
                blocked={blocked}
                error={apply.error}
                onSubmit={() => apply.mutate()}
                onCancel={onClose}
            >
                <Callout tone="warning">
                    The instance stops and stays stopped. Starts, restarts, deployments, console and file sessions,
                    backups, and workflow actions are refused until the hold is released. Its files and data stay.
                </Callout>
                {activeHolds.length > 0 && (
                    <div>
                        <p className="mb-1 font-medium">
                            {countNoun(activeHolds.length, "active hold")}
                        </p>
                        <HoldList target={target} holds={activeHolds} />
                    </div>
                )}
                <Field
                    label="Reason"
                    error={reason.trim() === "" ? "Explain why this hold is applied." : undefined}
                >
                    {links => (
                        <Input
                            {...links}
                            value={reason}
                            maxLength={500}
                            onChange={event => setReason(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Expires (optional)" error={expiryValid ? undefined : "Choose a valid time."}>
                    {links => (
                        <Input
                            {...links}
                            type="datetime-local"
                            value={expires}
                            onChange={event => setExpires(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

/** The hold state and controls on an instance's overview. */
export function HoldSection({instance}: {readonly instance: Instance}): ReactElement {
    const {can} = useWorkspace();
    const [opened, setOpened] = useState(false);
    const holds: readonly Hold[] = instance.holds ?? [];

    const place = {
        scopeId: instance.applicationId,
        environmentId: instance.environmentId,
        instanceId: instance.id,
    };

    const allowed: boolean = can("instance.control", place);

    const target: HoldTarget = {
        kind: "instance",
        id: instance.id,
        name: instance.name,
        scopeId: instance.applicationId,
        environmentId: instance.environmentId,
    };

    return (
        <Section
            title="Administrative hold"
            note={"A hold keeps this instance stopped and refuses actions that would start or change it, "
                + "while keeping its data."}
            actions={allowed
                ? <Button small icon="hold" onClick={() => setOpened(true)}>Apply hold</Button>
                : undefined}
        >
            <HoldList target={target} holds={holds} />
            {opened && (
                <HoldDialog target={target} activeHolds={holds} onClose={() => setOpened(false)} />
            )}
        </Section>
    );
}

/** The scope page control for holding a workspace root, group, or application. */
interface ScopeHoldProps {
    readonly scopeId: string;
    readonly name: string;
}

export function ScopeHoldButton({scopeId, name}: ScopeHoldProps): ReactElement | null {
    const {id, can} = useWorkspace();
    const [opened, setOpened] = useState(false);
    const allowed: boolean = can("instance.control", {scopeId: scopeId});

    const holds = useQuery({
        ...holdsQuery(id, {scopeId, active: true}),
        enabled: allowed,
    });

    if (!allowed) {
        return null;
    }

    const active: boolean = holds.data !== undefined && holds.data.length > 0;

    return (
        <>
            <Button
                icon="hold"
                tone={active ? "danger" : "plain"}
                onClick={() => setOpened(true)}
            >
                {active ? "Scope holds" : "Hold scope"}
            </Button>
            {opened && (
                <Dialog open title={`Administrative hold for ${name}`} onClose={() => setOpened(false)}>
                    {holds.error !== null && (
                        <div className="px-5 pb-4">
                            <Failure error={holds.error} subject="holds on this scope" retry={holds.refetch} />
                        </div>
                    )}
                    {holds.data === undefined && holds.error === null && (
                        <div className="px-5 pb-4"><Pending rows={2} /></div>
                    )}
                    {holds.data !== undefined && (
                        <div className="px-5 pb-5">
                            <p className="mb-1 text-ink-soft">
                                A hold on this scope applies to every instance it contains, including instances added
                                later.
                            </p>
                            <HoldList target={{kind: "scope", id: scopeId, name}} holds={holds.data} />
                        </div>
                    )}
                    <ScopeHoldForm scopeId={scopeId} name={name} onDone={() => setOpened(false)} />
                </Dialog>
            )}
        </>
    );
}

function ScopeHoldForm({
    scopeId,
    name,
    onDone,
}: {
    readonly scopeId: string;
    readonly name: string;
    readonly onDone: () => void;
}): ReactElement {
    const {id} = useWorkspace();
    const [reason, setReason] = useState("");
    const [expires, setExpires] = useState("");
    const client = useQueryClient();
    const announce = useToast();
    const expiry: number = expires === "" ? Number.NaN : Date.parse(expires);
    const expiryValid: boolean = expires === "" || !Number.isNaN(expiry);

    const apply = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/holds", {
            params: {path: {workspaceId: id}},
            body: {
                scopeId,
                reason: reason.trim(),
                ...(expires === "" ? {} : {expiresAt: new Date(expires).toISOString()}),
            },
        })),
        onSuccess: () => {
            announce(`Hold applied to ${name}`);
            onDone();
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "hold"]}),
        ]),
    });

    return (
        <div className="border-t border-rule px-5 pt-4 pb-5">
            <p className="mb-3 font-medium">Apply a hold to this scope</p>
            <div className="grid gap-3">
                <Field label="Reason" error={reason.trim() === "" ? "A reason is required." : undefined}>
                    {links => (
                        <Input
                            {...links}
                            value={reason}
                            maxLength={500}
                            onChange={event => setReason(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Expires (optional)" error={expiryValid ? undefined : "Choose a valid time."}>
                    {links => (
                        <Input
                            {...links}
                            type="datetime-local"
                            value={expires}
                            onChange={event => setExpires(event.target.value)}
                        />
                    )}
                </Field>
                {apply.error !== null && apply.error !== undefined && (
                    <p role="alert" className="text-fail">{apply.error.message}</p>
                )}
                <div className="flex justify-end gap-2">
                    <Button tone="quiet" onClick={onDone}>Cancel</Button>
                    <Button
                        tone="danger"
                        busy={apply.isPending}
                        disabled={reason.trim() === "" || !expiryValid}
                        onClick={() => apply.mutate()}
                    >
                        Apply hold
                    </Button>
                </div>
            </div>
        </div>
    );
}
