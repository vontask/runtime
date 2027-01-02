import {useMutation, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {refreshResources} from "@/api/refresh";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {Dialog, Form} from "@/ui/dialog";
import {Choice, Field, Textarea} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {REASON_LIMIT} from "./decision-dialog";
import type {LoopTarget} from "./loop-text";

type Reference = Schema<"LoopTargetReference">;

interface DialogProps {
    readonly targets: readonly LoopTarget[];
    readonly onDone?: () => void;
    readonly onClose: () => void;
}

/** Ends a suspension after somebody has seen what went missing. */
export function ReleaseDialog({targets, onDone, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [reason, setReasonText] = useState("");
    const [extent, setReleaseExtent] = useState<"once" | "accepted">("once");
    const client = useQueryClient();
    const announce = useToast();

    const title: string = targets.length === 1
        ? "Resume live changes?"
        : `Resume live changes for ${targets.length} applications?`;

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/loop/releases", {
            params: {path: {workspaceId: id}},
            body: {
                targets: targets.map(({applicationId, environmentId}) => ({applicationId, environmentId})),
                once: extent === "once",
                reason: reason.trim(),
            },
        })),
        onSuccess: ({items}) => {
            const ended: number = items.filter(item => item.accepted).length;

            if (ended > 0) {
                announce(ended === 1 ? "Live changes resumed" : `Live changes resumed for ${ended} applications`);
            }

            // Refusals stay on screen until they have been read.
            if (ended === items.length) {
                onClose();
                onDone?.();
            }
        },
        onSettled: () => refreshResources(client, id, resource => resource === "loop" || resource === "audit"),
    });

    const refused = mutation.data?.items.filter(item => !item.accepted) ?? [];

    if (refused.length > 0) {
        return (
            <Dialog open title={`${countNoun(refused.length, "application")} could not be resumed`} onClose={onClose}>
                <Form
                    action="Done"
                    busy={false}
                    error={null}
                    onSubmit={() => {
                        onClose();
                        onDone?.();
                    }}
                >
                    <ul className="border-t border-rule">
                        {refused.map(item => (
                            <li key={`${item.applicationId}/${item.environmentId}`} className="border-b border-rule py-2">
                                <span className="font-medium"><TargetName target={item} /></span>
                                <span className="block text-ink-soft">{item.message ?? item.code}</span>
                            </li>
                        ))}
                    </ul>
                </Form>
            </Dialog>
        );
    }

    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action="Resume"
                busy={mutation.isPending}
                blocked={reason.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Runtime paused live changes, because so many files disappeared that the loss may be an accident.
                    Until they resume, no edit of the application is published and no file is restored.
                </p>
                <ul className="border-t border-rule">
                    {targets.map(target => (
                        <SuspensionItem key={`${target.applicationId}/${target.environmentId}`} target={target} />
                    ))}
                </ul>
                <div className="grid gap-1.5">
                    <span className="font-medium">The missing files</span>
                    <Choice
                        label="The missing files"
                        value={extent}
                        options={[
                            {value: "once", label: "Are still a problem"},
                            {value: "accepted", label: "Are gone on purpose"},
                        ]}
                        onChange={setReleaseExtent}
                    />
                    <p className="text-note text-ink-mute">
                        {extent === "once"
                            ? "Runtime remembers the loss and pauses again if more files disappear."
                            : "The files that are there now count as complete. Later losses are measured against them."}
                    </p>
                </div>
                <Callout>
                    Afterwards the policy applies again. Where it undoes edits, the missing files are written back.
                    Where it publishes edits, a missing file leads to a change request at most.
                </Callout>
                <Field label="Reason" hint="Appears in the activity log.">
                    {links => (
                        <Textarea
                            {...links}
                            rows={2}
                            maxLength={REASON_LIMIT}
                            value={reason}
                            onChange={event => setReasonText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function TargetName({target: {applicationId, environmentId}}: {readonly target: Reference}): ReactElement {
    const {findScope, findEnvironment} = useWorkspace();

    return (
        <>
            {findScope(applicationId)?.scope.name ?? "An application"} in{" "}
            {findEnvironment(environmentId)?.name ?? "a removed environment"}
        </>
    );
}

function SuspensionItem({target}: {readonly target: LoopTarget}): ReactElement | null {
    const {slug} = useWorkspace();
    const {suspension, applicationId} = target;

    if (suspension === undefined) {
        return null;
    }

    const {code, missing, managed, instanceId, since} = suspension;

    return (
        <li className="border-b border-rule py-2">
            <span className="font-medium"><TargetName target={target} /></span>
            <span className="block text-ink-soft">
                {code === "loss"
                    ? `${missing} of ${countNoun(managed, "configured file")} went missing on one instance. `
                    : "The folder with the server files of an instance lost the mark that Runtime left in it, as if it "
                        + "had been replaced. "}
                Paused <Moment at={since} />.
            </span>
            <span className="flex flex-wrap gap-x-4">
                <Link
                    to="/$workspace/instances/$instanceId"
                    params={{workspace: slug, instanceId}}
                    className="underline decoration-edge underline-offset-3"
                >
                    Open the instance
                </Link>
                <Link
                    to="/$workspace/loop"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env, scope: applicationId, state: "all"})}
                    className="underline decoration-edge underline-offset-3"
                >
                    See its live changes
                </Link>
            </span>
        </li>
    );
}
