import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useMemo, useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {environmentsQuery, grantsQuery, membersQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {readRole, RoleField} from "@/features/settings/role-field";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Select} from "@/ui/field";
import {Refusal} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {BulkPreview} from "./bulk-preview";

type BulkMode = "add" | "remove";

export function BulkDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const {id, tree, holds} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [mode, setMode] = useState<BulkMode>("add");
    const [role, setRole] = useState("viewer");
    const [environmentId, setEnvironmentId] = useState("");
    const [subjects, setSubjects] = useState<readonly string[]>([]);
    const [targets, setTargets] = useState<readonly string[]>([]);
    const [removals, setRemovals] = useState<readonly string[]>([]);
    const [preview, setPreview] = useState<Schema<"AccessBulkPreview">>();

    const members = useQuery({...membersQuery(id), enabled: holds("access.manage")});
    const grants = useQuery({...grantsQuery(id), enabled: holds("access.manage")});
    const environments = useQuery(environmentsQuery(id));

    const scopes = useMemo(
        () => [...tree.nodes.values()]
            .sort((left, right) => left.scope.path.localeCompare(right.scope.path)),
        [tree.nodes],
    );

    const changes: Schema<"AccessBulkChange"> = mode === "add"
        ? {
            add: [{
                subjects: subjects.map(subjectId => ({kind: "user" as const, id: subjectId})),
                targets: targets.map(scopeId => ({scopeId})),
                ...readRole(role),
                ...(environmentId === "" ? {} : {environmentId}),
            }],
        }
        : {remove: removals.map(grantId => ({grantId}))};

    const ready: boolean = mode === "add"
        ? subjects.length > 0 && targets.length > 0
        : removals.length > 0;

    const resetPreview = (): void => {
        setPreview(undefined);
        previewMutation.reset();
        applyMutation.reset();
    };

    const previewMutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/access/bulk/preview", {
            params: {path: {workspaceId: id}},
            body: {changes},
        })),
        onSuccess: result => setPreview(result),
    });

    const applyMutation = useMutation({
        mutationFn: () => {
            if (preview === undefined) {
                throw new Error("Preview the change first.");
            }

            return unwrap(api.POST("/workspaces/{workspaceId}/access/bulk/apply", {
                params: {path: {workspaceId: id}, header: {"Idempotency-Key": createKey()}},
                body: {changes, digest: preview.digest},
            }));
        },
        onSuccess: async result => {
            const {add, update, remove} = result.changes;

            announce(`Access updated: ${add} added, ${update} changed, ${remove} removed`);

            await Promise.all(["grant", "member", "instance_access", "group"].map(resource =>
                client.invalidateQueries({queryKey: [id, resource]})));

            onClose();
        },
    });

    function toggle(list: readonly string[], value: string): readonly string[] {
        return list.includes(value) ? list.filter(item => item !== value) : [...list, value];
    }

    function submit(): void {
        if (preview === undefined) {
            previewMutation.mutate();
        } else {
            applyMutation.mutate();
        }
    }

    return (
        <Dialog
            open
            wide
            title="Change access for several people"
            summary="Preview what each person gains and loses before anything is saved."
            onClose={onClose}
        >
            <Form
                action={preview === undefined ? "Preview" : "Apply changes"}
                tone={mode === "remove" && preview !== undefined ? "danger" : "primary"}
                busy={previewMutation.isPending || applyMutation.isPending}
                blocked={!ready || preview?.approvalsRequired === true}
                error={previewMutation.error ?? applyMutation.error}
                onSubmit={submit}
                onCancel={onClose}
            >
                <Field label="Change">
                    {links => (
                        <Select
                            {...links}
                            value={mode}
                            onChange={event => {
                                setMode(event.target.value as BulkMode);
                                resetPreview();
                            }}
                        >
                            <option value="add">Give access</option>
                            <option value="remove">Remove access</option>
                        </Select>
                    )}
                </Field>
                {mode === "add" ? (
                    <>
                        <RoleField value={role} onChange={value => {
                            setRole(value);
                            resetPreview();
                        }} />
                        <Field label="Environment">
                            {links => (
                                <Select
                                    {...links}
                                    value={environmentId}
                                    onChange={event => {
                                        setEnvironmentId(event.target.value);
                                        resetPreview();
                                    }}
                                >
                                    <option value="">Every environment</option>
                                    {(environments.data ?? []).map(item => (
                                        <option key={item.id} value={item.id}>{item.name}</option>
                                    ))}
                                </Select>
                            )}
                        </Field>
                        <fieldset className="grid gap-2">
                            <legend className="font-medium">People</legend>
                            <div className="max-h-40 overflow-y-auto rounded-sm border border-rule p-2.5">
                                <div className="grid gap-1 sm:grid-cols-2">
                                    {(members.data ?? []).map(member => (
                                        <Checkbox
                                            key={member.userId}
                                            label={member.name}
                                            note={member.email}
                                            checked={subjects.includes(member.userId)}
                                            onChange={() => {
                                                setSubjects(toggle(subjects, member.userId));
                                                resetPreview();
                                            }}
                                        />
                                    ))}
                                </div>
                            </div>
                        </fieldset>
                        <fieldset className="grid gap-2">
                            <legend className="font-medium">Where</legend>
                            <div className="max-h-40 overflow-y-auto rounded-sm border border-rule p-2.5">
                                <div className="grid gap-1 sm:grid-cols-2">
                                    {scopes.map(({scope}) => (
                                        <Checkbox
                                            key={scope.id}
                                            label={scope.kind === "root" ? "Whole workspace" : scope.path}
                                            note={scope.kind === "root" ? undefined : scope.kind}
                                            checked={targets.includes(scope.id)}
                                            onChange={() => {
                                                setTargets(toggle(targets, scope.id));
                                                resetPreview();
                                            }}
                                        />
                                    ))}
                                </div>
                            </div>
                        </fieldset>
                    </>
                ) : (
                    <fieldset className="grid gap-2">
                        <legend className="font-medium">Access to remove</legend>
                        <div className="max-h-56 overflow-y-auto rounded-sm border border-rule p-2.5">
                            <div className="grid gap-1">
                                {(grants.data ?? []).map(grant => (
                                    <Checkbox
                                        key={grant.id}
                                        label={`${grant.subject.name} · ${grant.roleName ?? grant.role}`}
                                        note={tree.nodes.get(grant.scopeId)?.scope.path ?? "something you cannot see"}
                                        checked={removals.includes(grant.id)}
                                        onChange={() => {
                                            setRemovals(toggle(removals, grant.id));
                                            resetPreview();
                                        }}
                                    />
                                ))}
                            </div>
                        </div>
                    </fieldset>
                )}
                {preview !== undefined && <BulkPreview preview={preview} />}
                {mode === "add" && (
                    <p className="text-note text-ink-mute">
                        {countNoun(subjects.length, "person")} and {countNoun(targets.length, "place")} chosen.
                    </p>
                )}
                {previewMutation.error === null && applyMutation.error === null && !ready && (
                    <Refusal error={new Error(mode === "add"
                        ? "Choose at least one person and one place."
                        : "Choose the access to remove.")} />
                )}
            </Form>
        </Dialog>
    );
}
