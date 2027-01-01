import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useRef, useState} from "react";
import type {ReactElement} from "react";

import {api, ApiError, isCode, unwrap, type Schema} from "@/api/client";
import {templateQuery, templateVersionQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ViolationList} from "@/features/configuration/violation-list";
import {useCredentialGate} from "@/features/secrets/credential-gate";
import {Button, buttonClass} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Choice, Field, Input, Textarea} from "@/ui/field";
import {Failure, Pending, Refusal} from "@/ui/notice";
import {Page} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {DefinitionView} from "./definition-view";
import {ScopeField, useInitial} from "./scope-field";
import {parseDefinition, readViolations, STARTER, type Definition, type Violation} from "./template-definition";

type Template = Schema<"Template">;

/** Creates a template, or adds a version to the one that the address names. */
export function EditPage(): ReactElement {
    const {id} = useWorkspace();
    const {templateId} = useParams({strict: false});
    const template = useQuery({...templateQuery(id, templateId ?? ""), enabled: templateId !== undefined});
    const latest: number = template.data?.latestVersion ?? 0;
    const version = useQuery({...templateVersionQuery(id, templateId ?? "", latest), enabled: latest > 0});
    const error: Error | null = template.error ?? version.error;

    if (templateId === undefined) {
        return <DefinitionForm template={undefined} initial={STARTER} />;
    }

    if (error !== null) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure error={error} subject="this template" retry={() => template.refetch()} />
            </div>
        );
    }

    if (template.data === undefined || version.data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending rows={6} /></div>;
    }

    // Somebody else may publish a version meanwhile. What is typed here stays, and becomes the version after it.
    return <DefinitionForm key={templateId} template={template.data} initial={version.data.definition ?? {}} />;
}

interface FormProps {
    readonly template: Template | undefined;
    readonly initial: Definition;
}

type FormView = "document" | "preview";

function DefinitionForm({template, initial}: FormProps): ReactElement {
    const {id, slug} = useWorkspace();
    const root: string = useInitial();
    const [name, setTemplateName] = useState("");
    const [description, setDescriptionText] = useState("");
    const [scopeId, setScopeId] = useState(root);
    const [note, setVersionNote] = useState("");
    const [source, setSourceText] = useState(() => JSON.stringify(initial, null, 2));
    const [text, setJsonText] = useState(source);
    const [view, setFormView] = useState<FormView>("document");
    const chooser = useRef<HTMLInputElement>(null);
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();
    const gate = useCredentialGate();
    const parsed: Definition | string = parseDefinition(text);
    const mistake: string | undefined = typeof parsed === "string" ? parsed : undefined;
    const unchanged: boolean = template !== undefined && text === JSON.stringify(initial, null, 2);
    const unnamed: boolean = template === undefined && (name.trim() === "" || scopeId === "");

    const mutation = useMutation({
        mutationFn: async (definition: Definition): Promise<string> => {
            const remark = note.trim() === "" ? {} : {note: note.trim()};

            if (template === undefined) {
                const body = {scopeId, name: name.trim(), description: description.trim(), definition, ...remark};

                const created: Template = await gate(body, decided => unwrap(api.POST(
                    "/workspaces/{workspaceId}/templates",
                    {params: {path: {workspaceId: id}}, body: {...body, ...decided}},
                )));

                return created.id;
            }

            await gate(template, decided => unwrap(api.POST(
                "/workspaces/{workspaceId}/templates/{templateId}/versions",
                {
                    params: {path: {workspaceId: id, templateId: template.id}},
                    body: {definition, ...remark, ...decided},
                },
            )));

            return template.id;
        },
        onSuccess: async templateId => {
            await client.invalidateQueries({queryKey: [id, "template"]});

            announce(template === undefined ? `${name.trim()} created` : `New version of ${template.name} published`);

            await navigate({
                to: "/$workspace/templates/$templateId",
                params: {workspace: slug, templateId},
                search: previous => ({env: previous.env}),
            });
        },
    });

    async function openFile(file: File | undefined): Promise<void> {
        if (file === undefined) {
            return;
        }

        const content: string = await file.text();

        setSourceText(content);
        setJsonText(content);
        setFormView("document");
    }

    return (
        <Page
            title={template === undefined ? "New template" : `New version of ${template.name}`}
            trail={<TemplateTrail template={template} />}
            summary={template === undefined
                ? "Describe an application once, and create as many from it as you need."
                : "Versions never change. Applications keep the version they use until somebody upgrades them."}
        >
            <div className="grid max-w-4xl gap-5">
                {template === undefined && (
                    <div className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
                        <Field label="Name">
                            {links => (
                                <Input
                                    {...links}
                                    maxLength={100}
                                    value={name}
                                    onChange={event => setTemplateName(event.target.value)}
                                />
                            )}
                        </Field>
                        <ScopeField value={scopeId} onChange={setScopeId} />
                        <div className="sm:col-span-2">
                            <Field label="Description (optional)">
                                {links => (
                                    <Textarea
                                        {...links}
                                        rows={2}
                                        maxLength={2000}
                                        value={description}
                                        onChange={event => setDescriptionText(event.target.value)}
                                    />
                                )}
                            </Field>
                        </div>
                    </div>
                )}
                <section aria-label="Definition" className="grid grid-cols-[minmax(0,1fr)] gap-2">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                        <h2 className="text-lead font-semibold">Definition</h2>
                        <div className="flex flex-wrap items-center gap-2">
                            <Choice
                                label="Definition view"
                                value={view}
                                options={[{value: "document", label: "JSON"}, {value: "preview", label: "Preview"}]}
                                onChange={next => {
                                    // The editor starts again from this text when it returns.
                                    setSourceText(text);
                                    setFormView(next);
                                }}
                            />
                            <Button small onClick={() => chooser.current?.click()}>Open a file</Button>
                            <input
                                ref={chooser}
                                type="file"
                                hidden
                                accept=".json,application/json"
                                aria-label="Choose a definition file"
                                onChange={event => {
                                    void openFile(event.target.files?.[0]);

                                    event.target.value = "";
                                }}
                            />
                        </div>
                    </div>
                    <p className="max-w-3xl text-ink-soft">
                        <code className="font-mono text-code">workload</code> says how the application runs,{" "}
                        <code className="font-mono text-code">files</code> lists its files, and{" "}
                        <code className="font-mono text-code">variables</code> declares what each application can choose.
                        Refer to a variable as <code className="font-mono text-code">{"${name}"}</code>. Everybody who
                        can use the template can read it, so it must not contain secret values.
                    </p>
                    {view === "document" && (
                        <CodeView
                            key={source}
                            label="Edit definition"
                            path="template.json"
                            value={source}
                            onChange={setJsonText}
                        />
                    )}
                    {view === "preview" && typeof parsed !== "string" && (
                        <div className="mt-4"><DefinitionView definition={parsed} /></div>
                    )}
                    <p role="status" className="text-note text-fail empty:hidden">{mistake}</p>
                </section>
                <Field label="What changed (optional)" hint="Shown in the list of versions.">
                    {links => (
                        <Input
                            {...links}
                            maxLength={500}
                            value={note}
                            onChange={event => setVersionNote(event.target.value)}
                        />
                    )}
                </Field>
                <DefinitionRefusal error={mutation.error} />
            </div>
            <div className="sticky bottom-0 z-10 -mx-1 mt-4 flex flex-wrap items-center gap-2 bg-sheet px-1 py-3">
                <Button
                    tone="primary"
                    busy={mutation.isPending}
                    disabled={typeof parsed === "string" || unnamed || unchanged}
                    onClick={() => typeof parsed !== "string" && mutation.mutate(parsed)}
                >
                    {template === undefined ? "Create template" : "Publish version"}
                </Button>
                <Link
                    to={template === undefined ? "/$workspace/templates" : "/$workspace/templates/$templateId"}
                    params={{workspace: slug, templateId: template?.id ?? ""}}
                    search={previous => ({env: previous.env})}
                    className={buttonClass("quiet")}
                >
                    Cancel
                </Link>
                {unnamed && <p className="text-ink-mute">Give the template a name and choose where it belongs.</p>}
                {unchanged && <p className="text-ink-mute">Nothing differs from version {template?.latestVersion} yet.</p>}
            </div>
        </Page>
    );
}

export function TemplateTrail({template}: {readonly template: Template | undefined}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <nav aria-label="Path">
            <Link
                to="/$workspace/templates"
                params={{workspace: slug}}
                search={previous => ({env: previous.env})}
                className="hover:text-ink hover:underline"
            >
                Templates
            </Link>
            {template !== undefined && (
                <>
                    <span aria-hidden="true" className="mx-1.5">/</span>
                    <Link
                        to="/$workspace/templates/$templateId"
                        params={{workspace: slug, templateId: template.id}}
                        search={previous => ({env: previous.env})}
                        className="hover:text-ink hover:underline"
                    >
                        {template.name}
                    </Link>
                </>
            )}
        </nav>
    );
}

/** Lists everything that is wrong with a refused definition, so that it can be corrected in one go. */
export function DefinitionRefusal({error}: {readonly error: Error | null}): ReactElement | null {
    const violations: readonly Violation[] = error instanceof ApiError && isCode(error, "template_invalid")
        ? readViolations(error.details)
        : [];

    if (violations.length === 0) {
        return error === null ? null : <Refusal error={error} />;
    }

    return (
        <div role="alert" className="rounded-sm bg-fail-wash px-3 py-2.5">
            <p className="font-medium text-fail">This definition could never be part of a release</p>
            <ViolationList violations={violations} />
        </div>
    );
}
