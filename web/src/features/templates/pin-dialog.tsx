import {useQuery} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {templateVersionQuery, templateVersionsQuery, templatesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {usePin} from "@/features/drafts/working-draft";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Select} from "@/ui/field";
import {Callout, Failure, Pending} from "@/ui/notice";

import {VariableForm} from "./variable-form";
import {writeValues, type ValueDrafts} from "./variable-values";

type Template = Schema<"Template">;

interface DialogProps {
    readonly node: ScopeNode;
    readonly environmentId: string | undefined;
    readonly onClose: () => void;
}

/** Chooses a template and version for an existing application, and adds the pin and values to the working draft. */
export function PinDialog({node, environmentId, onClose}: DialogProps): ReactElement {
    const {id, slug, name: root, findScope, findEnvironment} = useWorkspace();
    const {data: templates, error, refetch} = useQuery(templatesQuery(id));
    const [chosenTemplate, setTemplateId] = useState("");
    const [chosenVersion, setChosenVersion] = useState<number>();
    const [drafts, setValueDrafts] = useState<ValueDrafts>({});
    const lineage: ReadonlySet<string> = new Set(traceLineage(node).map(({scope}) => scope.id));

    const available: readonly Template[] = (templates ?? []).filter(template =>
        template.archivedAt === undefined && lineage.has(template.scopeId));

    const template: Template | undefined = available.find(item => item.id === chosenTemplate) ?? available[0];
    const templateId: string = template?.id ?? "";
    const versions = useQuery({...templateVersionsQuery(id, templateId), enabled: templateId !== ""});
    const version: number = chosenVersion ?? template?.latestVersion ?? 0;

    const pinned = useQuery({
        ...templateVersionQuery(id, templateId, version),
        enabled: templateId !== "" && version > 0,
    });

    const variables = pinned.data?.definition?.variables ?? [];
    const written = writeValues(variables, drafts);
    const pin = usePin();
    const navigate = useNavigate();
    const subject: string = node.scope.kind === "root" ? root : node.scope.name;
    const stage: string | undefined = findEnvironment(environmentId)?.name;

    const blocked: boolean = template === undefined || pinned.data === undefined
        || Object.keys(written.problems).length > 0 || written.missing.length > 0;

    function chooseTemplate(next: string): void {
        setTemplateId(next);
        setChosenVersion(undefined);
        setValueDrafts({});
    }

    function chooseVersion(next: number): void {
        setChosenVersion(next);
        setValueDrafts({});
    }

    function submit(): void {
        if (template === undefined) {
            return;
        }

        pin.mutate({
            title: `Pin ${template.name} v${version} to ${subject}`,
            body: {
                scopeId: node.scope.id,
                ...(environmentId === undefined ? {} : {environmentId}),
                templateId: template.id,
                version,
                variables: [...written.values],
            },
        }, {
            onSuccess: draftId => {
                onClose();

                void navigate({
                    to: "/$workspace/drafts/$draftId",
                    params: {workspace: slug, draftId},
                    search: previous => ({env: previous.env}),
                });
            },
        });
    }

    return (
        <Dialog
            open
            wide
            title={`Use a template for ${subject}`}
            summary={stage === undefined
                ? "The pin is added to a draft, so its effect can be reviewed before publication."
                : `The pin applies to ${stage} and is added to a draft for review.`}
            onClose={onClose}
        >
            <Form
                action="Preview in a draft"
                busy={pin.isPending}
                blocked={blocked}
                error={pin.error}
                onSubmit={submit}
                onCancel={onClose}
            >
                {error !== null && templates === undefined && (
                    <Failure error={error} subject="the templates" retry={refetch} />
                )}
                {error === null && templates === undefined && <Pending rows={3} label="Loading templates" />}
                {templates !== undefined && available.length === 0 && (
                    <Callout>
                        No template can be used at this scope yet. Create a template in this scope or above it first.
                    </Callout>
                )}
                {available.length > 0 && (
                    <div className="grid gap-x-8 gap-y-4 sm:grid-cols-2">
                        <Field label="Template" hint="Templates that belong here or to a group above it.">
                            {links => (
                                <Select
                                    {...links}
                                    value={templateId}
                                    onChange={event => chooseTemplate(event.target.value)}
                                >
                                    {available.map(item => {
                                        const owner: ScopeNode | undefined = findScope(item.scopeId);

                                        return (
                                            <option key={item.id} value={item.id}>
                                                {owner === undefined
                                                    ? item.name
                                                    : `${item.name} (${describePath(owner, root)})`}
                                            </option>
                                        );
                                    })}
                                </Select>
                            )}
                        </Field>
                        <Field label="Version" hint="The application keeps this version until somebody changes it.">
                            {links => (
                                <Select
                                    {...links}
                                    value={version}
                                    disabled={versions.isPending}
                                    onChange={event => chooseVersion(Number(event.target.value))}
                                >
                                    {(versions.data ?? [{version, note: undefined}]).map(item => (
                                        <option key={item.version} value={item.version}>
                                            {`v${item.version}${
                                                item.version === template?.latestVersion ? " (newest)" : ""
                                            }`}
                                            {item.note === undefined || item.note === ""
                                                ? ""
                                                : `: ${item.note}`}
                                        </option>
                                    ))}
                                </Select>
                            )}
                        </Field>
                    </div>
                )}
                {pinned.error !== null && (
                    <Failure error={pinned.error} subject={`version ${version}`} retry={pinned.refetch} />
                )}
                {pinned.isPending && templateId !== "" && <Pending rows={3} label="Loading the variables" />}
                {variables.length > 0 && (
                    <VariableForm
                        variables={variables}
                        drafts={drafts}
                        problems={written.problems}
                        node={findScope(node.scope.id)}
                        environmentId={environmentId}
                        onChange={setValueDrafts}
                    />
                )}
                {available.length > 0 && (
                    <p className="text-ink-soft">
                        Nothing changes yet. The draft shows the exact difference for every application this reaches,
                        and running instances keep their release until you publish the draft and deploy.
                    </p>
                )}
                {written.missing.length > 0 && (
                    <p className="text-ink-mute">Still needed: {written.missing.join(", ")}</p>
                )}
            </Form>
        </Dialog>
    );
}
