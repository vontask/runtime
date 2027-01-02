import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams, useSearch} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {templateQuery, templateVersionQuery, templateVersionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {useDraft, usePin} from "@/features/drafts/working-draft";
import {describePath} from "@/features/scopes/place-field";
import {Button, buttonClass} from "@/ui/button";
import {Field, Input, Select} from "@/ui/field";
import {Callout, Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {Page} from "@/ui/page";
import {createSlug} from "@/ui/slug";

import {useParents} from "./scope-field";
import {useCrumbs} from "./template-crumbs";
import {VariableForm} from "./variable-form";
import {writeValues, type ValueDrafts, type WrittenValues} from "./variable-values";

type Template = Schema<"Template">;

export function ApplyPage(): ReactElement {
    const {id} = useWorkspace();
    const {templateId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(templateQuery(id, templateId));

    if (error !== null && data === undefined) {
        return <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this template" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending rows={6} /></div>;
    }

    return <ApplyForm key={data.id} template={data} />;
}

function ApplyForm({template}: {readonly template: Template}): ReactElement {
    const {id, slug: workspace, name: root, findScope} = useWorkspace();
    const {id: templateId, scopeId, latestVersion, archivedAt} = template;
    const parents: readonly ScopeNode[] = useParents(scopeId);
    const [name, setApplicationName] = useState("");
    const [slug, setApplicationSlug] = useState<string>();
    const [parentId, setParentId] = useState(parents[0]?.scope.id ?? "");
    const [version, setTemplateVersion] = useState(latestVersion);
    const [drafts, setValueDrafts] = useState<ValueDrafts>({});
    /** Remembered, so that trying again after a failure does not create a second application. */
    const [created, setCreatedScope] = useState<Schema<"Scope">>();
    const {draft} = useDraft();
    /** Somebody who came to add an instance goes on with where it runs. */
    const onward: boolean = useSearch({strict: false}).show === "instance";
    const pin = usePin();
    const client = useQueryClient();
    const navigate = useNavigate();
    const crumbs: readonly ReactElement[] = useCrumbs(template);
    const versions = useQuery(templateVersionsQuery(id, templateId));
    const pinned = useQuery(templateVersionQuery(id, templateId, version));
    const variables = pinned.data?.definition?.variables ?? [];
    const written: WrittenValues = writeValues(variables, drafts);
    const address: string = slug ?? createSlug(name);
    const invalid: boolean = Object.keys(written.problems).length > 0;

    const blocked: boolean = pinned.data === undefined || invalid || written.missing.length > 0
        || (created === undefined && (name.trim() === "" || address === "" || parentId === ""));

    const mutation = useMutation({
        mutationFn: async () => {
            const scope: Schema<"Scope"> = created ?? await unwrap(api.POST("/workspaces/{workspaceId}/scopes", {
                params: {path: {workspaceId: id}},
                body: {parentId, kind: "application", name: name.trim(), slug: address},
            }));

            setCreatedScope(scope);

            await client.invalidateQueries({queryKey: [id, "scope"]});

            const draftId: string = await pin.mutateAsync({
                title: `Create ${scope.name}`,
                body: {scopeId: scope.id, templateId, version, variables: [...written.values]},
            });

            return {draftId, applicationId: scope.id};
        },
        onSuccess: ({draftId, applicationId}) => onward
            ? navigate({
                to: "/$workspace/instances/new",
                params: {workspace},
                search: previous => ({env: previous.env, scope: applicationId, item: draftId}),
            })
            : navigate({
                to: "/$workspace/drafts/$draftId",
                params: {workspace, draftId},
                search: previous => ({env: previous.env}),
            }),
    });

    if (archivedAt !== undefined || parents.length === 0) {
        return (
            <Page title="Create application" crumbs={crumbs}>
                <Empty
                    title={archivedAt === undefined
                        ? "You cannot create an application here"
                        : "This template is archived"}
                >
                    {archivedAt === undefined
                        ? "Creating one needs permission to manage scopes and to change configuration where the "
                            + "template can be used. A workspace administrator can grant both."
                        : "Applications that use it keep working, but no other application can start to use it."}
                </Empty>
            </Page>
        );
    }

    return (
        <Page
            title="Create application"
            crumbs={crumbs}
            summary={`From ${template.name}. The application is created at once, and how it runs goes into a draft `
                + "for you to review."}
        >
            <form
                className="grid max-w-2xl gap-8"
                onSubmit={event => {
                    event.preventDefault();

                    if (!blocked) {
                        mutation.mutate();
                    }
                }}
            >
                {created === undefined
                    ? (
                        <section aria-label="Application" className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
                            <Field label="Name">
                                {links => (
                                    <Input
                                        {...links}
                                        autoFocus
                                        maxLength={100}
                                        value={name}
                                        onChange={event => setApplicationName(event.target.value)}
                                    />
                                )}
                            </Field>
                            <Field label="Slug" hint="Forms the path. Lowercase letters, digits, and hyphens.">
                                {links => (
                                    <Input
                                        {...links}
                                        code
                                        maxLength={63}
                                        value={address}
                                        onChange={event => setApplicationSlug(event.target.value.toLowerCase())}
                                    />
                                )}
                            </Field>
                            <Field label="Inside" hint="Everything set there applies to the application too.">
                                {links => (
                                    <Select
                                        {...links}
                                        value={parentId}
                                        onChange={event => setParentId(event.target.value)}
                                    >
                                        {parents.map(node => (
                                            <option key={node.scope.id} value={node.scope.id}>
                                                {describePath(node, root)}
                                            </option>
                                        ))}
                                    </Select>
                                )}
                            </Field>
                            <Field
                                label="Template version"
                                hint="The application keeps this version until somebody upgrades it."
                            >
                                {links => (
                                    <Select
                                        {...links}
                                        value={version}
                                        onChange={event => setTemplateVersion(Number(event.target.value))}
                                    >
                                        {(versions.data ?? [{version}]).map(item => (
                                            <option key={item.version} value={item.version}>
                                                {`v${item.version}${item.version === latestVersion ? " (newest)" : ""}`}
                                            </option>
                                        ))}
                                    </Select>
                                )}
                            </Field>
                        </section>
                    )
                    : (
                        <Callout tone={mutation.isError ? "warning" : "neutral"}>
                            {created.name} has been created{mutation.isError
                                ? ", but how it runs has not been added to a draft. Correct the problem below and "
                                    + "continue. No second application is created."
                                : "."}
                        </Callout>
                    )}
                {pinned.error !== null && (
                    <Failure error={pinned.error} subject={`version ${version}`} retry={pinned.refetch} />
                )}
                {pinned.isPending && <Pending rows={4} label="Loading the variables" />}
                {variables.length > 0 && (
                    <VariableForm
                        variables={variables}
                        drafts={drafts}
                        problems={written.problems}
                        node={findScope(created?.id ?? parentId)}
                        onChange={setValueDrafts}
                    />
                )}
                <Refusal error={mutation.error} />
                <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
                    <Button type="submit" tone="primary" busy={mutation.isPending} disabled={blocked}>
                        {created === undefined && !onward ? "Create and review" : "Continue"}
                    </Button>
                    <Link
                        to="/$workspace/templates/$templateId"
                        params={{workspace, templateId}}
                        search={previous => ({env: previous.env})}
                        className={buttonClass("quiet")}
                    >
                        Cancel
                    </Link>
                    {written.missing.length > 0 && (
                        <p className="text-ink-mute">Still needed: {written.missing.join(", ")}</p>
                    )}
                    {written.missing.length === 0 && draft !== undefined && (
                        <p className="text-ink-mute">This is added to your draft “{draft.title}”.</p>
                    )}
                </div>
            </form>
        </Page>
    );
}
