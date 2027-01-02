import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Picker} from "@/ui/picker";
import {createSlug} from "@/ui/slug";
import {useToast} from "@/ui/toast";

import {listChoices} from "./place-field";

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
    edit: "Rename",
};

export function ScopeDialog({intent, onClose}: DialogProps): ReactElement {
    const {kind, node} = intent;
    const {id, slug: workspaceSlug, name: workspaceName, tree, can} = useWorkspace();
    const editing: boolean = kind === "edit";
    const [name, setScopeName] = useState(editing ? node.scope.name : "");
    const [slug, setScopeSlug] = useState(editing ? node.scope.slug : undefined);
    const [parent, setParentId] = useState(node.scope.id);
    const address: string = slug ?? createSlug(name);
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const parents: readonly ScopeNode[] = [...tree.nodes.values()].filter(({scope}) =>
        scope.kind !== "application" && can("scope.manage", {scopeId: scope.id}));

    const home = editing ? node.parent?.scope : tree.nodes.get(parent)?.scope;
    const prefix: string = home === undefined || home.kind === "root" ? "" : `${home.path}/`;

    const mutation = useMutation({
        mutationFn: (): Promise<Schema<"Scope">> => {
            if (kind === "edit") {
                return unwrap(api.PATCH("/workspaces/{workspaceId}/scopes/{scopeId}", {
                    params: {path: {workspaceId: id, scopeId: node.scope.id}},
                    body: {name: name.trim(), slug: address},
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

    return (
        <Dialog open title={TITLES[kind]} onClose={onClose}>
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
                <Field
                    label="Slug"
                    hint={address === ""
                        ? "Forms the path. Lowercase letters, digits, and hyphens."
                        : <>Its path is <span className="font-mono text-code break-all">{prefix}{address}</span></>}
                >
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
                {!editing && (
                    <Field label="Belongs to" hint="It uses everything that is set there.">
                        {links => (
                            <Picker
                                {...links}
                                value={parent}
                                options={listChoices(parents, workspaceName)}
                                onChange={setParentId}
                            />
                        )}
                    </Field>
                )}
            </Form>
        </Dialog>
    );
}
