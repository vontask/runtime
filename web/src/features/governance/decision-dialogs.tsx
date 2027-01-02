import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Textarea} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {useVerdict, type Matter} from "./matter";
import type {PersonNames} from "./policy-text";
import {RequirementList} from "./requirement-list";
import type {Digests} from "./standing";

interface DialogProps {
    readonly matter: Matter;
    readonly onClose: () => void;
}

interface ApproveProps extends DialogProps {
    /** What the reader has in front of them, which is all that the approval covers. */
    readonly digests: Digests;
}

const COVERAGE: Readonly<Record<Matter["kind"], string>> = {
    proposal: "Your approval covers exactly what this page shows. It stops counting if the change or its effect "
        + "becomes different.",
    deployment: "Your approval covers this release and these rollout settings. It does not start the rollout.",
};

export function ApproveDialog({matter, digests, onClose}: ApproveProps): ReactElement {
    const [comment, setCommentText] = useState("");
    const announce = useToast();

    const mutation = useVerdict(matter, () => {
        announce("Approved");

        onClose();
    });

    return (
        <Dialog open title="Approve" onClose={onClose}>
            <Form
                action="Approve"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate({
                    action: "approve",
                    body: {...digests, ...(comment.trim() === "" ? {} : {comment: comment.trim()})},
                })}
                onCancel={onClose}
            >
                <p className="text-ink-soft">{COVERAGE[matter.kind]}</p>
                <Field label="Comment (optional)">
                    {links => (
                        <Textarea
                            {...links}
                            autoFocus
                            rows={3}
                            maxLength={2000}
                            value={comment}
                            onChange={event => setCommentText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

const REJECTIONS: Readonly<Record<Matter["kind"], string>> = {
    proposal: "This closes the change request. A rejected draft opens for editing again, and has to be submitted and "
        + "approved again.",
    deployment: "This cancels the deployment. Deploying the release again needs a new deployment.",
};

export function RejectDialog({matter, onClose}: DialogProps): ReactElement {
    const [reason, setReasonText] = useState("");
    const announce = useToast();

    const mutation = useVerdict(matter, () => {
        announce("Rejected");

        onClose();
    });

    return (
        <Dialog open title="Reject" onClose={onClose}>
            <Form
                action="Reject"
                tone="danger"
                busy={mutation.isPending}
                blocked={reason.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate({action: "reject", body: {comment: reason.trim()}})}
                onCancel={onClose}
            >
                <p className="text-ink-soft">{REJECTIONS[matter.kind]}</p>
                <Field label="What has to change">
                    {links => (
                        <Textarea
                            {...links}
                            autoFocus
                            rows={3}
                            maxLength={2000}
                            value={reason}
                            onChange={event => setReasonText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface OverrideProps extends DialogProps {
    /** Exactly the unmet requirements. The server refuses any other list. */
    readonly requirements: readonly Schema<"Requirement">[];
    readonly names: PersonNames;
    /** Completes "This will", such as "publish the draft". */
    readonly effect: string;
}

export function OverrideDialog({matter, requirements, names, effect, onClose}: OverrideProps): ReactElement {
    const [reason, setReasonText] = useState("");
    const [understood, setUnderstood] = useState(false);
    const announce = useToast();

    const mutation = useVerdict(matter, () => {
        announce("Requirements overridden");

        onClose();
    });

    return (
        <Dialog open title="Override approval requirements" onClose={onClose}>
            <Form
                action="Override"
                tone="danger"
                busy={mutation.isPending}
                blocked={reason.trim() === "" || !understood}
                error={mutation.error}
                onSubmit={() => mutation.mutate({
                    action: "override",
                    body: {
                        reason: reason.trim(),
                        requirements: requirements.map(({policyId, version}) => ({policyId, version})),
                    },
                })}
                onCancel={onClose}
            >
                <Callout tone="warning">
                    For emergencies only. This will {effect} without the approvals below. It is recorded under your
                    name with the reason, and announced as an attention event.
                </Callout>
                <section>
                    <h3 className="mb-1.5 font-medium">You would go without</h3>
                    <RequirementList requirements={requirements} names={names} />
                </section>
                <Field label="Why this cannot wait">
                    {links => (
                        <Textarea
                            {...links}
                            rows={3}
                            maxLength={2000}
                            value={reason}
                            onChange={event => setReasonText(event.target.value)}
                        />
                    )}
                </Field>
                <Checkbox
                    label={requirements.length === 1
                        ? "Go without this requirement"
                        : `Go without these ${requirements.length} requirements`}
                    checked={understood}
                    onChange={setUnderstood}
                />
            </Form>
        </Dialog>
    );
}
