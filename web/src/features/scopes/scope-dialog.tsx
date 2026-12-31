import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {createSlug} from "@/ui/slug";
import {useToast} from "@/ui/toast";

import {MoveImpact} from "./move-impact";

export interface ScopeIntent {
    readonly kind: "application" | "group" | "edit";
    /** The parent of a new scope, or the scope being edited. */
    readonly node: ScopeNode;
}

interface DialogProps {
    readonly intent: ScopeIntent;
    readonly onClose: () => void;
}

const TITLES: Readonly<Record<ScopeIntent["kind"], string>> = {
    application: "New application",
    group: "New group",
    edit: "Rename or move",
};

export function ScopeDialog({intent, onClose}: DialogProps): ReactElement {
    const {kind, node} = intent;
    const {id, slug: workspaceSlug, name: workspaceName, tree, can} = useWorkspace();
    const editing: boolean = kind === "edit";
    const [name, setScopeName] = useState(editing ? node.scope.name : "");
    const [slug, setScopeSlug] = useState(editing ? node.scope.slug : undefined);
    const [parent, setParentId] = useState(editing ? node.parent?.scope.id ?? "" : node.scope.id);
    const address: string = slug ?? createSlug(name);
    const moved: boolean = editing && parent !== node.parent?.scope.id;
    const renamed: boolean = editing && (name.trim() !== node.scope.name || address !== node.scope.slug);
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const parents: readonly ScopeNode[] = [...tree.nodes.values()].filter(candidate => {
        const {scope} = candidate;

        return scope.kind !== "application"
            && can("scope.manage", {scopeId: scope.id})
            && !(editing && traceLineage(candidate).includes(node));
    });

    const mutation = useMutation({
        mutationFn: (): Promise<Schema<"Scope">> => {
            if (kind === "edit") {
                return unwrap(api.PATCH("/workspaces/{workspaceId}/scopes/{scopeId}", {
                    params: {path: {workspaceId: id, scopeId: node.scope.id}},
                    body: {name: name.trim(), slug: address, ...(moved ? {parentId: parent} : {})},
                }));
            }

            return unwrap(api.POST("/workspaces/{workspaceId}/scopes", {
                params: {path: {workspaceId: id}},
                body: {parentId: parent, kind, name: name.trim(), slug: address},
            }));
        },
        onSuccess: async scope => {
            await client.invalidateQueries({queryKey: [id]});

            onClose();

            if (editing) {
                announce(`${scope.name} updated`);

                return;
            }

            await navigate({
                to: "/$workspace/scopes/$scopeId/$view",
                params: {workspace: workspaceSlug, scopeId: scope.id, view: "state"},
                search: previous => ({env: previous.env}),
            });
        },
    });

    if (moved && needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "scope.move", resourceId: node.scope.id, parentId: parent}}}
                refusal={mutation.error}
                note={renamed
                    ? "The proposal covers the move only. Save the new name or slug by itself, which needs no approval."
                    : undefined}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open wide={moved} title={TITLES[kind]} onClose={onClose}>
            <Form
                action={editing ? "Save" : `Create ${kind}`}
                busy={mutation.isPending}
                blocked={name.trim() === "" || address === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            required
                            maxLength={100}
                            value={name}
                            onChange={event => setScopeName(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Slug" hint="Forms the path. Lowercase letters, digits, and hyphens.">
                    {links => (
                        <Input
                            {...links}
                            code
                            required
                            maxLength={63}
                            value={address}
                            onChange={event => setScopeSlug(event.target.value.toLowerCase())}
                        />
                    )}
                </Field>
                <Field label="Inside" hint="Everything set on the parent applies here too.">
                    {links => (
                        <Select {...links} value={parent} onChange={event => setParentId(event.target.value)}>
                            {parents.map(({scope}) => (
                                <option key={scope.id} value={scope.id}>
                                    {scope.kind === "root" ? `${workspaceName} (workspace)` : scope.path}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                {moved && (
                    <>
                        <Callout tone="warning">
                            Moving changes the inherited configuration and access of {node.scope.name}
                            {node.scope.kind === "group" ? " and everything inside it" : ""}, and publishes a revision.
                            Running instances keep their release until the next deployment.
                        </Callout>
                        <section>
                            <h3 className="mb-1.5 font-semibold">Affected applications</h3>
                            <MoveImpact scopeId={node.scope.id} parentId={parent} />
                        </section>
                    </>
                )}
            </Form>
        </Dialog>
    );
}
