import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Scope} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {scopeArchiveQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Violations} from "@/features/drafts/violations";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {countNoun} from "@/features/groups/group-text";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input} from "@/ui/field";
import {Callout, Failure, Pending} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {useFormer} from "./former";

interface DialogProps {
    readonly scope: Scope;
    readonly onClose: () => void;
}

/** What an archive covers besides the scope itself, or nothing for a scope that covers only itself. */
export function describeCover({kind}: Scope, {groups, applications}: Schema<"ScopeArchive">): string | undefined {
    const inner: readonly string[] = [
        ...(kind === "group" && groups > 1 ? [countNoun(groups - 1, "group")] : []),
        ...(kind === "group" && applications > 0 ? [countNoun(applications, "application")] : []),
    ];

    return inner.length === 0 ? undefined : inner.join(" and ");
}

/** Takes a scope out of use. Whatever still runs has to be retired in the same step. */
export function ArchiveDialog({scope, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [retiring, setRetireInstances] = useState(false);
    const archive = useQuery(scopeArchiveQuery(id, scope.id));
    const client = useQueryClient();
    const announce = useToast();
    const cover: string | undefined = archive.data === undefined ? undefined : describeCover(scope, archive.data);
    const instances: number = archive.data?.instances ?? 0;

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/scopes/{scopeId}/archive", {
            params: {path: {workspaceId: id, scopeId: scope.id}},
            body: {retireInstances: retiring},
        })),
        onSuccess: async () => {
            announce(`${scope.name} archived`);

            onClose();

            await client.invalidateQueries({queryKey: [id]});
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{
                    kind: "change",
                    change: {action: "scope.archive", resourceId: scope.id, archival: {retireInstances: retiring}},
                }}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`Archive ${scope.name}?`} onClose={onClose}>
            <Form
                action="Archive"
                tone="danger"
                busy={mutation.isPending}
                blocked={archive.data === undefined || (instances > 0 && !retiring)}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {archive.error !== null && (
                    <Failure error={archive.error} subject="what this covers" retry={archive.refetch} />
                )}
                {archive.isPending && <Pending rows={2} label="Counting what this covers" />}
                {archive.data !== undefined && (
                    <>
                        <p>
                            {cover === undefined ? "It" : `It and everything that belongs to it (${cover})`} will leave
                            ordinary lists and can no longer be changed, deployed, or scaled. The settings, history,
                            and address are kept, and you can restore it under Settings, Archive.
                        </p>
                        {instances > 0 && (
                            <>
                                <Callout tone="warning">
                                    {countNoun(instances, "instance")} still {instances === 1 ? "exists" : "exist"}.
                                    Archiving is only possible if you retire
                                    {instances === 1 ? " it" : " them"} as well.
                                </Callout>
                                <Checkbox
                                    label={instances === 1 ? "Retire the instance" : "Retire all instances"}
                                    note="They stop and are removed. Their data is retained as usual."
                                    checked={retiring}
                                    onChange={setRetireInstances}
                                />
                            </>
                        )}
                    </>
                )}
            </Form>
        </Dialog>
    );
}

/** Brings an archived scope back, once its configuration has been checked against the present tree. */
export function RestoreDialog({scope, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [allowed, setAllowViolations] = useState(false);
    const archive = useQuery(scopeArchiveQuery(id, scope.id));
    const former = useFormer();
    const client = useQueryClient();
    const announce = useToast();
    const cover: string | undefined = archive.data === undefined ? undefined : describeCover(scope, archive.data);
    const violations: readonly Schema<"Violation">[] = archive.data?.violations ?? [];

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/scopes/{scopeId}/restore", {
            params: {path: {workspaceId: id, scopeId: scope.id}},
            body: {allowViolations: allowed},
        })),
        onSuccess: async () => {
            announce(`${scope.name} restored`);

            onClose();

            await client.invalidateQueries({queryKey: [id]});
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{
                    kind: "change",
                    change: {action: "scope.restore", resourceId: scope.id, restoration: {allowViolations: allowed}},
                }}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`Restore ${scope.name}?`} onClose={onClose}>
            <Form
                action="Restore"
                busy={mutation.isPending}
                blocked={archive.data === undefined || (violations.length > 0 && !allowed)}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {archive.error !== null && (
                    <Failure error={archive.error} subject="the configuration" retry={archive.refetch} />
                )}
                {archive.isPending && <Pending rows={2} label="Checking the configuration" />}
                {archive.data !== undefined && (
                    <p>
                        {cover === undefined ? "It" : `It and what was archived with it (${cover})`} will be in use
                        again and take the present settings of the groups above. Nothing starts until you deploy or
                        scale it.
                    </p>
                )}
                {violations.length > 0 && (
                    <>
                        <Violations
                            title="The configuration does not fit what is in use now"
                            violations={violations}
                            nameFormer={scopeId => former.get(scopeId)?.name}
                        />
                        <Checkbox
                            label="Restore it anyway"
                            note="Until this is repaired, publishing can be refused and no release can be built."
                            checked={allowed}
                            onChange={setAllowViolations}
                        />
                    </>
                )}
            </Form>
        </Dialog>
    );
}

/** Deletes an archived scope for good, which takes its exact path. */
export function DeleteDialog({scope, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [confirmation, setConfirmation] = useState("");
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.DELETE("/workspaces/{workspaceId}/scopes/{scopeId}", {
            params: {path: {workspaceId: id, scopeId: scope.id}, query: {confirm: confirmation}},
        })),
        onSuccess: async () => {
            announce(`${scope.name} deleted`);

            onClose();

            await client.invalidateQueries({queryKey: [id]});
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "scope.delete", resourceId: scope.id, confirmation}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title={`Delete ${scope.name}?`} onClose={onClose}>
            <Form
                action="Delete for good"
                tone="danger"
                busy={mutation.isPending}
                blocked={confirmation !== scope.path}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {scope.kind === "group" ? "It and everything archived in it" : "It"} can never be restored. Access,
                    policies, and group memberships that name it end. Its revisions, releases, and audit records stay
                    readable, and its slug becomes free.
                </p>
                <Field label="Confirm the path" hint={`Type ${scope.path} to delete it.`}>
                    {links => (
                        <Input
                            {...links}
                            code
                            autoFocus
                            value={confirmation}
                            onChange={event => setConfirmation(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
