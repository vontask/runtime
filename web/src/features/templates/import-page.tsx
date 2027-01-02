import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useEffect, useRef, useState} from "react";
import type {DragEvent, ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {templateQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {isFields} from "@/features/configuration/workload-layers";
import {useCredentialGate} from "@/features/secrets/credential-gate";
import {Button, buttonClass} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Field, Input, Textarea} from "@/ui/field";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {DefinitionView} from "./definition-view";
import {DefinitionRefusal} from "./edit-page";
import {FindingList} from "./finding-list";
import {ScopeField, useInitial} from "./scope-field";
import {useCrumbs} from "./template-crumbs";

type Template = Schema<"Template">;
type Conversion = Schema<"TemplateConversion">;

/** The largest Egg that the server reads. */
const CONTENT_LIMIT = 1024 * 1024;

const DEFAULT_PORT = "25565";

/** Converts an Egg into a template, or into another version of the one that the address names. */
export function ImportPage(): ReactElement {
    const {id} = useWorkspace();
    const {templateId} = useParams({strict: false});
    const adding: boolean = templateId !== undefined;
    const {data, error, refetch} = useQuery({...templateQuery(id, templateId ?? ""), enabled: adding});

    if (error !== null) {
        return <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this template" retry={refetch} /></div>;
    }

    if (templateId !== undefined && data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    return <ImportFlow key={templateId} template={data} />;
}

/** What was sent for the report on screen. Saving sends exactly this, so nothing unread is ever stored. */
interface Reading {
    readonly request: Schema<"TemplateImport">;
    readonly conversion: Conversion;
}

function ImportFlow({template}: {readonly template: Template | undefined}): ReactElement {
    const {id, slug} = useWorkspace();
    const root: string = useInitial();
    const [scopeId, setScopeId] = useState(template?.scopeId ?? root);
    const [content, setEggText] = useState("");
    const [port, setPortText] = useState(DEFAULT_PORT);
    const [description, setDescription] = useState("");
    const [note, setNote] = useState("");
    const [reading, setEggReading] = useState<Reading>();
    const [returned, setReviewLeft] = useState(false);
    const [name, setTemplateName] = useState("");
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();
    const gate = useCredentialGate();

    const crumbs: readonly ReactElement[] = useCrumbs(template);

    const inspection = useMutation({
        mutationFn: async (request: Schema<"TemplateImport">): Promise<Reading> => ({
            request,
            conversion: await unwrap(api.POST("/workspaces/{workspaceId}/templates/import", {
                params: {path: {workspaceId: id}},
                body: {...request, preview: true},
            })),
        }),
        onSuccess: result => {
            setEggReading(result);
            setTemplateName(result.conversion.name);

            window.scrollTo({top: 0});
        },
    });

    const storage = useMutation({
        mutationFn: (request: Schema<"TemplateImport">) => gate(request, decided => unwrap(api.POST(
            "/workspaces/{workspaceId}/templates/import",
            {params: {path: {workspaceId: id}}, body: {...request, ...decided}},
        ))),
        onSuccess: async ({template: stored}) => {
            await client.invalidateQueries({queryKey: [id, "template"]});

            announce(`${stored?.name ?? name} saved`);

            await navigate({
                to: "/$workspace/templates/$templateId",
                params: {workspace: slug, templateId: stored?.id ?? template?.id ?? ""},
                search: previous => ({env: previous.env}),
            });
        },
    });

    if (reading !== undefined) {
        const {request, conversion} = reading;

        return (
            <Review
                template={template}
                conversion={conversion}
                name={name}
                busy={storage.isPending}
                error={storage.error}
                onRename={setTemplateName}
                onSave={() => storage.mutate({...request, ...(template === undefined ? {name: name.trim()} : {})})}
                onReturn={() => {
                    setEggReading(undefined);
                    setReviewLeft(true);

                    storage.reset();
                }}
            />
        );
    }

    const number: number = /^\d{1,5}$/.test(port) ? Number(port) : 0;
    const size: number = content.length > CONTENT_LIMIT / 4 ? new TextEncoder().encode(content).length : content.length;
    const excess: boolean = size > CONTENT_LIMIT;
    const outside: boolean = number < 1 || number > 65_535;

    return (
        <Page
            title={template === undefined ? "Import an Egg" : "Import a version"}
            crumbs={crumbs}
            summary={"Runtime converts exported Eggs from Pterodactyl and Pelican. You see what became of every part "
                + "before anything is saved, and nothing in the Egg runs while it is read."}
        >
            <form
                className="grid grid-cols-[minmax(0,1fr)] gap-x-10 gap-y-5 xl:grid-cols-[minmax(0,1fr)_24rem]"
                onSubmit={event => {
                    event.preventDefault();

                    inspection.mutate({
                        scopeId,
                        content,
                        port: number,
                        ...(description.trim() === "" ? {} : {description: description.trim()}),
                        ...(note.trim() === "" ? {} : {note: note.trim()}),
                        ...(template === undefined ? {} : {templateId: template.id}),
                    });
                }}
            >
                <EggField content={content} excess={excess} onChange={setEggText} />
                <div className="grid content-start gap-5">
                    {template === undefined && <ScopeField value={scopeId} onChange={setScopeId} />}
                    <Field
                        label="Port of the application"
                        hint="An Egg does not say which port its application uses. It is opened for TCP and UDP."
                        error={outside && port !== "" ? "Enter a port from 1 to 65535." : undefined}
                    >
                        {links => (
                            <Input
                                {...links}
                                inputMode="numeric"
                                className="max-w-32"
                                value={port}
                                onChange={event => setPortText(event.target.value.trim())}
                            />
                        )}
                    </Field>
                    <Field
                        label="Description (optional)"
                        hint={template === undefined
                            ? "Defaults to the Egg's description."
                            : "Leave blank to keep this template's description."}
                    >
                        {links => (
                            <Textarea
                                {...links}
                                rows={3}
                                maxLength={2000}
                                value={description}
                                onChange={event => setDescription(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Version note (optional)" hint="What changed in this imported version.">
                        {links => (
                            <Input
                                {...links}
                                maxLength={500}
                                value={note}
                                onChange={event => setNote(event.target.value)}
                            />
                        )}
                    </Field>
                </div>
                <div className="grid gap-3 xl:col-span-2">
                    <DefinitionRefusal error={inspection.error} />
                    <div className="flex flex-wrap gap-2">
                        <Button
                            type="submit"
                            tone="primary"
                            autoFocus={returned}
                            busy={inspection.isPending}
                            disabled={content.trim() === "" || excess || outside || scopeId === ""}
                        >
                            Read the Egg
                        </Button>
                        <Link
                            to="/$workspace/templates"
                            params={{workspace: slug}}
                            search={previous => ({env: previous.env})}
                            className={buttonClass("quiet")}
                        >
                            Cancel
                        </Link>
                    </div>
                </div>
            </form>
        </Page>
    );
}

interface EggProps {
    readonly content: string;
    readonly excess: boolean;
    readonly onChange: (content: string) => void;
}

function EggField({content, excess, onChange}: EggProps): ReactElement {
    const [hovered, setDropHovered] = useState(false);
    const chooser = useRef<HTMLInputElement>(null);

    async function read(file: File | undefined): Promise<void> {
        // The start of a file that is too large is enough to refuse it, and spares the page the rest.
        if (file !== undefined) {
            onChange(await file.slice(0, CONTENT_LIMIT + 1).text());
        }
    }

    function drop(event: DragEvent): void {
        if (event.dataTransfer.types.includes("Files")) {
            event.preventDefault();

            void read(event.dataTransfer.files[0]);
        }

        setDropHovered(false);
    }

    return (
        <div
            onDragOver={event => {
                if (event.dataTransfer.types.includes("Files")) {
                    event.preventDefault();

                    setDropHovered(true);
                }
            }}
            onDragLeave={() => setDropHovered(false)}
            onDrop={drop}
            className={`grid gap-2 ${hovered ? "rounded-sm outline-2 outline-offset-8 outline-here" : ""}`}
        >
            <Field
                label="Egg"
                hint="Choose or drop the exported file, or paste its content. JSON and YAML both work."
                error={excess ? "This is larger than 1 MiB, which is the largest Egg that Runtime reads." : undefined}
            >
                {links => (
                    <Textarea
                        {...links}
                        code
                        rows={14}
                        placeholder={"{\n    \"meta\": {\"version\": \"PTDL_v2\"},\n    \"name\": \"…\""}
                        value={content}
                        onChange={event => onChange(event.target.value)}
                    />
                )}
            </Field>
            <Button className="justify-self-start" onClick={() => chooser.current?.click()}>Choose a file</Button>
            <input
                ref={chooser}
                type="file"
                hidden
                accept=".json,.yaml,.yml,application/json"
                aria-label="Choose an exported Egg"
                onChange={event => {
                    void read(event.target.files?.[0]);

                    // The same file can then be chosen again.
                    event.target.value = "";
                }}
            />
        </div>
    );
}

interface ReviewProps {
    readonly template: Template | undefined;
    readonly conversion: Conversion;
    readonly name: string;
    readonly busy: boolean;
    readonly error: Error | null;
    readonly onRename: (name: string) => void;
    readonly onSave: () => void;
    readonly onReturn: () => void;
}

function Review(props: ReviewProps): ReactElement {
    const {template, conversion, name, busy, error, onRename, onSave, onReturn} = props;
    const {description, origin, definition, report, credentials} = conversion;
    const count: number = credentials?.warnings.length ?? 0;
    const heading = useRef<HTMLHeadingElement>(null);
    const crumbs: readonly ReactElement[] = useCrumbs(template);
    const install: unknown = definition.workload?.["install"];
    const script: unknown = isFields(install) ? install["script"] : undefined;

    // The form that held the focus is gone.
    useEffect(() => heading.current?.focus(), []);

    return (
        <Page
            title={`Review ${conversion.name}`}
            crumbs={crumbs}
            summary="Nothing has been saved yet. Read what Runtime made of the Egg, and then save it as a template."
        >
            <section className="max-w-5xl">
                <h2 ref={heading} tabIndex={-1} className="mb-2 text-lead font-semibold outline-none">
                    What became of the Egg
                </h2>
                <FindingList report={report} />
                <p className="mt-2 text-note text-ink-mute">Export version {origin}</p>
                {count > 0 && (
                    <div className="mt-3 max-w-3xl">
                        <Callout tone="warning">
                            {count === 1
                                ? "One value looks like a credential. You decide about it when you save."
                                : `${count} values look like credentials. You decide about each when you save.`}
                        </Callout>
                    </div>
                )}
            </section>
            {typeof script === "string" && (
                <Section
                    title="Installation script"
                    note="Read this before you deploy an application that uses the template."
                >
                    <div className="mt-2 grid max-w-5xl gap-3">
                        <Callout tone="warning">
                            Whoever wrote the Egg also wrote this script. It has not run. It runs on one of your
                            machines, in a container of its own, once an application that uses it is deployed.
                        </Callout>
                        <CodeView label="Installation script" path="install.sh" value={script} />
                    </div>
                </Section>
            )}
            <div className="mt-9 max-w-5xl"><DefinitionView definition={definition} /></div>
            <Section
                title={template === undefined
                    ? "Save as a template"
                    : `Save as version ${template.latestVersion + 1}`}
            >
                <form
                    className="mt-2 grid max-w-xl gap-4"
                    onSubmit={event => {
                        event.preventDefault();

                        onSave();
                    }}
                >
                    {description !== "" && <p className="break-words text-ink-soft">{description}</p>}
                    {template === undefined && (
                        <Field label="Name">
                            {links => (
                                <Input
                                    {...links}
                                    maxLength={100}
                                    value={name}
                                    onChange={event => onRename(event.target.value)}
                                />
                            )}
                        </Field>
                    )}
                    <DefinitionRefusal error={error} />
                    <div className="flex flex-wrap gap-2">
                        <Button
                            type="submit"
                            tone="primary"
                            busy={busy}
                            disabled={template === undefined && name.trim() === ""}
                        >
                            {template === undefined ? "Save template" : "Save version"}
                        </Button>
                        <Button tone="quiet" onClick={onReturn}>Back to the Egg</Button>
                    </div>
                </form>
            </Section>
        </Page>
    );
}
