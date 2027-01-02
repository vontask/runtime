import {useInfiniteQuery, useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {bulkPreviewQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {HookChooser} from "@/features/hooks/hook-chooser";
import {PENDING_CHOICE, readSelection, type HookChoice} from "@/features/hooks/hook-text";
import {Button} from "@/ui/button";
import {DateField} from "@/ui/date-field";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Callout, Pending} from "@/ui/notice";
import {useSettled} from "@/ui/settled";
import {Status} from "@/ui/status";

import {VERBS, type BulkAction} from "./bulk-text";

const ACTIONS: readonly BulkAction[] = ["start", "restart", "stop", "hold", "release", "run-hooks"];

interface ActionsProps {
    readonly selection: Schema<"BulkSelection">;
    readonly actions?: readonly BulkAction[];
    readonly onDone: () => void;
}

/** Start, restart, stop, and change hooks for whatever is selected, which the server resolves when the dialog opens. */
export function BulkActions({selection, actions = ACTIONS, onDone}: ActionsProps): ReactElement {
    const [action, setBulkAction] = useState<BulkAction>();

    return (
        <>
            {actions.map(item => (
                <Button key={item} small icon={item} onClick={() => setBulkAction(item)}>{VERBS[item]}</Button>
            ))}
            {action !== undefined && (
                <BulkDialog
                    action={action}
                    selection={selection}
                    onDone={onDone}
                    onClose={() => setBulkAction(undefined)}
                />
            )}
        </>
    );
}

interface DialogProps {
    readonly action: BulkAction;
    readonly selection: Schema<"BulkSelection">;
    readonly onDone: () => void;
    readonly onClose: () => void;
}

interface Pace {
    readonly batch: string;
    readonly parallel: string;
    readonly failures: string;
}

/** The server's own defaults, which are safe for a fleet of any size. */
const PACE: Pace = {batch: "25", parallel: "5", failures: "3"};

function readCount(text: string, lowest: number, highest: number): number | undefined {
    const count: number = text.trim() === "" ? Number.NaN : Number(text);

    return Number.isInteger(count) && count >= lowest && count <= highest ? count : undefined;
}

function BulkDialog({action, selection, onDone, onClose}: DialogProps): ReactElement {
    const {id, slug} = useWorkspace();
    const [key] = useState(createKey);
    const [text, setSearchText] = useState("");
    const [pace, setBulkPace] = useState(PACE);
    const [reason, setReason] = useState("");
    const [expires, setExpires] = useState("");
    const [choice, setHookChoice] = useState<HookChoice>(PENDING_CHOICE);
    const hooking: boolean = action === "run-hooks";
    const hooks = hooking ? readSelection(choice) : undefined;
    const search: string = useSettled(text.trim());
    const preview = useInfiniteQuery(bulkPreviewQuery(id, selection, search));
    const client = useQueryClient();
    const navigate = useNavigate();
    const first: Schema<"BulkPreview"> | undefined = preview.data?.pages[0];
    const batchSize: number | undefined = readCount(pace.batch, 1, 5000);
    const parallel: number | undefined = readCount(pace.parallel, 1, 100);
    const failureLimit: number | undefined = readCount(pace.failures, 0, 5000);
    const paced: boolean = batchSize !== undefined && parallel !== undefined && failureLimit !== undefined;
    const holdable: boolean = action !== "hold" || reason.trim() !== "";
    const expiry: number = expires === "" ? Number.NaN : Date.parse(expires);
    const expiryValid: boolean = action !== "hold" || expires === "" || !Number.isNaN(expiry);

    const mutation = useMutation({
        mutationFn: (digest: string) => unwrap(api.POST("/workspaces/{workspaceId}/bulk-operations", {
            params: {path: {workspaceId: id}, header: {"Idempotency-Key": key}},
            body: {
                action,
                selection,
                digest,
                ...(hooks === undefined ? {} : {hooks}),
                ...(paced ? {batchSize, parallel, failureLimit} : {}),
                ...((action === "hold" || action === "release") && reason.trim() !== ""
                    ? {reason: reason.trim()}
                    : {}),
                ...(action === "hold" && expires !== ""
                    ? {expiresAt: new Date(expires).toISOString()}
                    : {}),
            },
        })),
        onSuccess: async ({id: bulkId}) => {
            onClose();
            onDone();

            await navigate({
                to: "/$workspace/bulk-operations/$bulkId",
                params: {workspace: slug, bulkId},
                search: previous => ({env: previous.env}),
            });
        },
        // The selection may hold other instances by now, so the reader has to see them before trying again.
        onError: () => client.invalidateQueries({queryKey: [id, "bulk_operation", "preview"]}),
    });

    const {total = 0, refused = 0, applications = []} = first ?? {};
    const allowed: number = total - refused;

    const verb: string = hooking ? "Run hooks on" : VERBS[action];

    const title: string = first === undefined
        ? `${verb} instances?`
        : `${verb} ${countNoun(allowed, "instance")}?`;

    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action={VERBS[action]}
                tone={action === "stop" ? "danger" : "primary"}
                busy={mutation.isPending}
                blocked={allowed === 0 || !paced || !holdable || !expiryValid || (hooking && hooks === undefined)}
                error={mutation.error ?? preview.error}
                onSubmit={() => first !== undefined && mutation.mutate(first.digest)}
                onCancel={onClose}
            >
                <p>{describeEffect(action)}</p>
                {(action === "hold" || action === "release") && (
                    <div className="grid gap-4 sm:grid-cols-2">
                        <Field
                            label={action === "hold" ? "Reason" : "Reason (optional)"}
                            error={action === "hold" && reason.trim() === "" ? "Explain why the instances are held."
                                : undefined}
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
                        {action === "hold" && (
                            <Field
                                label="Expires (optional)"
                                error={expiryValid ? undefined : "Choose a valid time."}
                            >
                                {links => (
                                    <DateField
                                        {...links}
                                        mode="moment"
                                        optional
                                        value={expires}
                                        onChange={setExpires}
                                    />
                                )}
                            </Field>
                        )}
                    </div>
                )}
                {hooking && <HookChooser choice={choice} onChange={setHookChoice} />}
                {preview.isPending && <Pending rows={3} label="Working out which instances" />}
                {first !== undefined && (
                    <>
                        {refused > 0 && (
                            <Callout tone="warning">
                                You may not control {refused} of the {total} instances. Nothing happens there, and the
                                result says “Refused”.
                            </Callout>
                        )}
                        {first.incomplete && (
                            <Callout tone="warning">
                                The selection also holds instances that you cannot see. Nothing happens to them.
                            </Callout>
                        )}
                        <details open={total <= 10}>
                            <summary className="cursor-pointer font-medium">
                                {countNoun(total, "instance")} in {countNoun(applications.length, "application")}
                            </summary>
                            {applications.length > 1 && (
                                <p className="mt-1 text-ink-soft">
                                    {applications.slice(0, 12).map(({name, count}) => `${name} ${count}`).join(", ")}
                                    {applications.length > 12 && `, and ${applications.length - 12} more`}
                                </p>
                            )}
                            {total > 10 && (
                                <Input
                                    type="search"
                                    aria-label="Find among these instances"
                                    placeholder="Find an instance"
                                    className="mt-2"
                                    value={text}
                                    onChange={event => setSearchText(event.target.value)}
                                />
                            )}
                            <ul className="mt-2 max-h-48 overflow-y-auto border-t border-rule">
                                {preview.data?.pages.flatMap(page => page.items).map(target => (
                                    <li
                                        key={target.instanceId}
                                        className="flex flex-wrap items-center justify-between gap-x-3 border-b border-rule py-1"
                                    >
                                        <span className="font-mono text-code">{target.name}</span>
                                        {target.refused && <Status tone="warning">Not yours to control</Status>}
                                    </li>
                                ))}
                            </ul>
                            <More query={preview} label="Load more" />
                        </details>
                        <details>
                            <summary className="cursor-pointer font-medium">
                                Batches of {batchSize ?? "…"}, pausing after more than{" "}
                                {countNoun(failureLimit ?? 0, "failure")}
                            </summary>
                            <div className="mt-2 grid gap-4 sm:grid-cols-3">
                                <PaceField
                                    label="In each batch"
                                    value={pace.batch}
                                    valid={batchSize !== undefined}
                                    limits="1 to 5,000"
                                    onChange={batch => setBulkPace({...pace, batch})}
                                />
                                <PaceField
                                    label="At once"
                                    value={pace.parallel}
                                    valid={parallel !== undefined}
                                    limits="1 to 100"
                                    onChange={value => setBulkPace({...pace, parallel: value})}
                                />
                                <PaceField
                                    label="Tolerated failures"
                                    value={pace.failures}
                                    valid={failureLimit !== undefined}
                                    limits="0 to 5,000"
                                    onChange={failures => setBulkPace({...pace, failures})}
                                />
                            </div>
                        </details>
                    </>
                )}
            </Form>
        </Dialog>
    );
}

interface PaceProps {
    readonly label: string;
    readonly value: string;
    readonly valid: boolean;
    readonly limits: string;
    readonly onChange: (value: string) => void;
}

function PaceField({label, value, valid, limits, onChange}: PaceProps): ReactElement {
    return (
        <Field label={label} hint={limits} error={valid ? undefined : `Use ${limits}.`}>
            {links => (
                <Input {...links} inputMode="numeric" value={value} onChange={event => onChange(event.target.value)} />
            )}
        </Field>
    );
}

function describeEffect(action: BulkAction): string {
    switch (action) {
        case "start":
            return "Each instance starts on the release it already has.";
        case "stop":
            return "They stay stopped until someone starts them again. Their files stay where they are.";
        case "restart":
            return "They restart in batches, regardless of how many instances their applications can spare. "
                + "To keep an application available, restart it from its own page.";
        case "hold":
            return "Each instance stops and stays stopped until its hold is released. Its files and data remain.";
        case "release":
            return "Instances whose own hold is released can be started again. "
                + "Holds from a group or the workspace stay.";
        case "run-hooks":
            return "Each application keeps running. No file changes, and nothing else restarts or reloads.";
    }
}
