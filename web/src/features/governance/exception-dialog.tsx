import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {policiesQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Textarea} from "@/ui/field";
import {Callout, Failure, Pending} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {needsApproval, ProposeDialog} from "./propose-dialog";

/** One file, or one key of it, that detection took for a credential. */
export interface ExceptionSubject {
    readonly applicationId: string;
    readonly environmentId: string;
    readonly path: string;
    /** Empty for the whole file. */
    readonly key: readonly string[];
}

interface DialogProps {
    readonly subject: ExceptionSubject;
    readonly onClose: () => void;
}

/** An exception makes a protected value ordinary configuration, which takes a permission of its own. */
export function canExempt(subject: ExceptionSubject, can: Workspace["can"]): boolean {
    const place = {scopeId: subject.applicationId, environmentId: subject.environmentId};

    return can("policy.manage", place) && can("secret.declassify", place);
}

/** Keeps characters of a real path from being read as a pattern. */
export function quotePath(path: string): string {
    return path.replace(/[\\*?[]/gu, "\\$&");
}

/** Adds a rule for exactly one place to the policy of the application, or to a new one. */
export function amendSettings(
    settings: Schema<"PolicySettings"> | undefined,
    rule: Schema<"DetectionRule">,
): Schema<"PolicySettings"> {
    return {
        mandatory: settings?.mandatory ?? false,
        approvals: 0,
        separateAuthors: false,
        separatePublisher: false,
        detection: {...settings?.detection, rules: [...settings?.detection?.rules ?? [], rule]},
    };
}

/** Says that a value is not a credential. The value itself is never shown here. */
export function ExceptionDialog({subject, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const {applicationId, environmentId, path, key} = subject;
    const [reason, setReasonText] = useState("");
    const policies = useQuery(policiesQuery(id));
    const client = useQueryClient();
    const announce = useToast();

    const present: Schema<"Policy"> | undefined = policies.data?.find(policy => policy.kind === "detection"
        && policy.scopeId === applicationId
        && policy.environmentId === environmentId
        && policy.path === undefined);

    const settings: Schema<"PolicySettings"> = amendSettings(present?.settings, {
        pattern: quotePath(path),
        ...(key.length === 0 ? {} : {key: [...key]}),
        treatment: "ordinary",
        reason: reason.trim(),
    });

    const created: Schema<"PolicyCreate"> = {kind: "detection", scopeId: applicationId, environmentId, settings};

    const mutation = useMutation({
        mutationFn: () => present === undefined
            ? unwrap(api.POST("/workspaces/{workspaceId}/policies", {
                params: {path: {workspaceId: id}},
                body: created,
            }))
            : unwrap(api.PUT("/workspaces/{workspaceId}/policies/{policyId}", {
                params: {path: {workspaceId: id, policyId: present.id}},
                body: {version: present.version, settings},
            })),
        onSuccess: () => {
            announce("Exception added");

            onClose();
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "policy"]}),
    });

    if (needsApproval(mutation.error)) {
        const change: Schema<"ProposalChange"> = present === undefined
            ? {action: "policy.create", policy: created}
            : {action: "policy.update", resourceId: present.id, update: {version: present.version, settings}};

        return (
            <ProposeDialog
                subject={{kind: "change", change}}
                refusal={mutation.error}
                initial={reason}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog
            open
            title="Not a credential?"
            summary={(
                <span className="font-mono text-code break-all">
                    {path}{key.length > 0 && <span className="block">{key.join(".")}</span>}
                </span>
            )}
            onClose={onClose}
        >
            <Form
                action="Add exception"
                busy={mutation.isPending}
                blocked={reason.trim() === "" || !policies.isSuccess}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {policies.isPending && <Pending rows={1} />}
                {policies.error !== null && (
                    <Failure error={policies.error} subject="the detection policies" retry={policies.refetch} />
                )}
                <Callout tone="warning">
                    {key.length === 0 ? "The content of this file" : "This value"} then counts as ordinary
                    configuration. It leaves the machine, and everyone who reads the configuration can read it.
                </Callout>
                <p>
                    The exception covers exactly this {key.length === 0 ? "file" : "key"} of the application in this
                    environment. It joins the detection policy there. The next report of the machine takes it into
                    account.
                </p>
                <Field label="Reason">
                    {links => (
                        <Textarea
                            {...links}
                            autoFocus
                            rows={2}
                            maxLength={500}
                            value={reason}
                            onChange={event => setReasonText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
