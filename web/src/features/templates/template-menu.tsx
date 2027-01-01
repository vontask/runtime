import {useMutation, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button, buttonClass} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Textarea} from "@/ui/field";
import {Divider, Item, Menu} from "@/ui/menu";
import {useToast} from "@/ui/toast";

interface MenuProps {
    readonly template: Schema<"Template">;
}

export function TemplateMenu({template}: MenuProps): ReactElement | null {
    const {slug, can} = useWorkspace();
    const {id: templateId, scopeId, archivedAt} = template;
    const [step, setDialogStep] = useState<"rename" | "archive" | "restore">();
    const navigate = useNavigate();

    function openImport(): void {
        void navigate({
            to: "/$workspace/templates/$templateId/import",
            params: {workspace: slug, templateId},
            search: previous => ({env: previous.env}),
        });
    }

    if (!can("config.write", {scopeId})) {
        return null;
    }

    if (archivedAt !== undefined) {
        return (
            <>
                <Button icon="archive" onClick={() => setDialogStep("restore")}>Restore template</Button>
                {step === "restore" && <RestoreDialog template={template} onClose={() => setDialogStep(undefined)} />}
            </>
        );
    }

    return (
        <>
            <Menu trigger={<Button icon="more" aria-label="Template actions" />}>
                <Item icon="draft" onSelect={() => setDialogStep("rename")}>Rename or describe</Item>
                <Item icon="download" onSelect={openImport}>Import an Egg as a new version</Item>
                <Divider />
                <Item icon="archive" danger onSelect={() => setDialogStep("archive")}>Archive</Item>
            </Menu>
            <Link
                to="/$workspace/templates/$templateId/new"
                params={{workspace: slug, templateId}}
                search={previous => ({env: previous.env})}
                className={buttonClass()}
            >
                New version
            </Link>
            {step === "rename" && <RenameDialog template={template} onClose={() => setDialogStep(undefined)} />}
            {step === "archive" && <ArchiveDialog template={template} onClose={() => setDialogStep(undefined)} />}
        </>
    );
}

interface DialogProps extends MenuProps {
    readonly onClose: () => void;
}

function RenameDialog({template, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const [name, setTemplateName] = useState(template.name);
    const [description, setDescriptionText] = useState(template.description);
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PATCH("/workspaces/{workspaceId}/templates/{templateId}", {
            params: {path: {workspaceId: id, templateId: template.id}},
            body: {name: name.trim(), description: description.trim()},
        })),
        onSuccess: async () => {
            announce(`${name.trim()} saved`);

            onClose();

            await client.invalidateQueries({queryKey: [id, "template"]});
        },
    });

    return (
        <Dialog open title={`Rename or describe ${template.name}`} onClose={onClose}>
            <Form
                action="Save"
                busy={mutation.isPending}
                blocked={name.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setTemplateName(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Description (optional)">
                    {links => (
                        <Textarea
                            {...links}
                            rows={4}
                            maxLength={2000}
                            value={description}
                            onChange={event => setDescriptionText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function RestoreDialog({template: {id: templateId, name}, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/templates/{templateId}/restore", {
            params: {path: {workspaceId: id, templateId}},
        })),
        onSuccess: async () => {
            announce(`${name} restored`);

            onClose();

            await client.invalidateQueries({queryKey: [id, "template"]});
        },
    });

    return (
        <Dialog open title={`Restore ${name}?`} onClose={onClose}>
            <Form
                action="Restore template"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    {name} becomes available for new applications again. Its existing versions and descriptions stay
                    unchanged. If another template now uses its name, choose a new name for this one first.
                </p>
            </Form>
        </Dialog>
    );
}

function ArchiveDialog({template: {id: templateId, name}, onClose}: DialogProps): ReactElement {
    const {id, slug} = useWorkspace();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/templates/{templateId}", {
            params: {path: {workspaceId: id, templateId}},
        })),
        onSuccess: async () => {
            announce(`${name} archived`);

            await navigate({
                to: "/$workspace/templates",
                params: {workspace: slug},
                search: previous => ({env: previous.env}),
            });

            await client.invalidateQueries({queryKey: [id, "template"]});
        },
    });

    return (
        <Dialog open title={`Archive ${name}?`} onClose={onClose}>
            <Form
                action="Archive template"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    Applications that use {name} keep working and can still return to an earlier version of it. Nobody
                    can create another application from it, and its name becomes free. This cannot be undone.
                </p>
            </Form>
        </Dialog>
    );
}
