import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type ApiError, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Textarea} from "@/ui/field";
import {Callout} from "@/ui/notice";

import {describeChange} from "./change-text";
import {useDirectory} from "./directory";
import {readRequirements} from "./policy-text";
import {RequirementList} from "./requirement-list";

/** Whether an action was refused only because a policy asks for approval first. */
export function needsApproval(error: unknown): error is ApiError {
    return isCode(error, "approval_required");
}

/** One reference to a line, without blanks and repeats. */
export function readTickets(text: string): string[] {
    return [...new Set(text.split("\n").map(line => line.trim()).filter(line => line !== ""))];
}

export type ProposalSubject =
    | {readonly kind: "draft"; readonly draft: Schema<"Draft">}
    | {readonly kind: "change"; readonly change: Schema<"ProposalChange">};

interface DialogProps {
    readonly subject: ProposalSubject;
    /** The refusal that led here, which lists the requirements. */
    readonly refusal?: ApiError | undefined;
    /** What the reader already wrote, so nobody has to type it twice. */
    readonly initial?: string;
    readonly note?: string | undefined;
    readonly onClose: () => void;
}

const TICKET_LIMIT = 20;

/** Turns a draft, or an administrative change that was refused, into a proposal. */
export function ProposeDialog({subject, refusal, initial = "", note, onClose}: DialogProps): ReactElement {
    const {id, slug} = useWorkspace();
    const [reason, setReasonText] = useState(initial);
    const [references, setTicketText] = useState("");
    const directory = useDirectory();
    const client = useQueryClient();
    const navigate = useNavigate();
    const requirements: readonly Schema<"Requirement">[] = refusal === undefined ? [] : readRequirements(refusal);
    const tickets: string[] = readTickets(references);

    const problem: string | undefined = tickets.length > TICKET_LIMIT || tickets.some(ticket => ticket.length > 500)
        ? `Use at most ${TICKET_LIMIT} references of 500 characters.`
        : undefined;

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/proposals", {
            params: {path: {workspaceId: id}},
            body: {
                ...(subject.kind === "draft" ? {draftId: subject.draft.id} : {change: subject.change}),
                reason: reason.trim(),
                ...(tickets.length === 0 ? {} : {tickets}),
            },
        })),
        onSuccess: async proposal => {
            onClose();

            await navigate({
                to: "/$workspace/proposals/$proposalId",
                params: {workspace: slug, proposalId: proposal.id},
                search: previous => ({env: previous.env}),
            });

            await Promise.all(["proposal", "draft"].map(resource => client.invalidateQueries({
                queryKey: [id, resource],
            })));
        },
    });

    return (
        <Dialog
            open
            title={refusal === undefined ? "Submit for approval" : "This needs approval"}
            summary={subject.kind === "draft" ? subject.draft.title : describeChange(subject.change, directory)}
            onClose={onClose}
        >
            <Form
                action="Submit for approval"
                busy={mutation.isPending}
                blocked={reason.trim() === "" || problem !== undefined}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {requirements.length > 0 && <RequirementList requirements={requirements} names={directory.names} />}
                <p className="text-ink-soft">
                    {subject.kind === "draft"
                        ? "The draft cannot be edited while it is under review. Rejecting or cancelling opens it again."
                        : "Nothing has changed yet. Once approved, somebody with the same access as you applies it."}
                </p>
                {note !== undefined && <Callout tone="warning">{note}</Callout>}
                <Field label="Reason">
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
                <Field label="Ticket references (optional)" hint="A link or an ID on each line." error={problem}>
                    {links => (
                        <Textarea
                            {...links}
                            rows={2}
                            value={references}
                            onChange={event => setTicketText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
