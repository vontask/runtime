import {useQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {templateQuery, templateVersionQuery, templateVersionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {usePin} from "@/features/drafts/working-draft";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Select} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Failure, Pending} from "@/ui/notice";

import {compareDefinitions, type Comparison, type Pin} from "./template-definition";
import {VariableForm} from "./variable-form";
import {nameVariable, writeValues, type ValueDrafts, type WrittenValues} from "./variable-values";

type Template = Schema<"Template">;

/** Where a version is pinned, and which one. */
export interface UpgradePlace {
    readonly scopeId: string;
    readonly environmentId: string | undefined;
    readonly version: number;
}

interface DialogProps {
    readonly template: Template;
    readonly place: UpgradePlace;
    readonly onClose: () => void;
}

/** Chooses another version. The draft then shows its exact effect on every application before anything changes. */
export function UpgradeDialog({template, place, onClose}: DialogProps): ReactElement {
    const {id, slug, findScope, findEnvironment} = useWorkspace();
    const {id: templateId, name, latestVersion} = template;
    const {scopeId, environmentId, version: current} = place;
    const [version, setTargetVersion] = useState(current < latestVersion ? latestVersion : current - 1);
    const [drafts, setValueDrafts] = useState<ValueDrafts>({});
    const versions = useQuery(templateVersionsQuery(id, templateId));
    const before = useQuery(templateVersionQuery(id, templateId, current));
    const after = useQuery(templateVersionQuery(id, templateId, version));
    const pin = usePin();
    const navigate = useNavigate();
    const node = findScope(scopeId);
    const subject: string = node?.scope.kind === "root" ? "the workspace" : node?.scope.name ?? "this place";
    const error: Error | null = before.error ?? after.error;

    const comparison: Comparison | undefined = before.data === undefined || after.data === undefined
        ? undefined
        : compareDefinitions(before.data.definition ?? {}, after.data.definition ?? {});

    const written: WrittenValues = writeValues(comparison?.added ?? [], drafts);
    const setting: string = environmentId === undefined ? "" : ` in ${findEnvironment(environmentId)?.name ?? "it"}`;

    function submit(): void {
        pin.mutate({
            title: `Move ${subject} to ${name} v${version}`,
            body: {
                scopeId,
                templateId,
                version,
                variables: [...written.values],
                ...(environmentId === undefined ? {} : {environmentId}),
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
            title={`Change the version of ${name}`}
            summary={`${subject}${setting} uses v${current}.`}
            onClose={onClose}
        >
            <Form
                action="Preview in a draft"
                busy={pin.isPending}
                blocked={comparison === undefined
                    || written.missing.length > 0
                    || Object.keys(written.problems).length > 0}
                error={pin.error}
                onSubmit={submit}
                onCancel={onClose}
            >
                <Field label="Version">
                    {links => (
                        <Select
                            {...links}
                            className="max-w-md"
                            value={version}
                            onChange={event => setTargetVersion(Number(event.target.value))}
                        >
                            {(versions.data ?? [{version, note: undefined}])
                                .filter(item => item.version !== current)
                                .map(item => (
                                    <option key={item.version} value={item.version}>
                                        {`v${item.version}${item.version === latestVersion ? " (newest)" : ""}`}
                                        {item.note === undefined || item.note === "" ? "" : `: ${item.note}`}
                                    </option>
                                ))}
                        </Select>
                    )}
                </Field>
                {error !== null && <Failure error={error} subject="these versions" retry={() => after.refetch()} />}
                {comparison === undefined && error === null && <Pending rows={3} label="Comparing the versions" />}
                {comparison !== undefined && <ComparisonList comparison={comparison} version={version} />}
                {comparison !== undefined && comparison.added.length > 0 && (
                    <VariableForm
                        variables={comparison.added}
                        drafts={drafts}
                        problems={written.problems}
                        node={node}
                        environmentId={environmentId}
                        onChange={setValueDrafts}
                    />
                )}
                <p className="text-ink-soft">
                    Nothing changes yet. The draft shows the exact difference for every application it reaches, and
                    running instances keep their release until you publish the draft and deploy.
                </p>
            </Form>
        </Dialog>
    );
}

interface ListProps {
    readonly comparison: Comparison;
    readonly version: number;
}

function ComparisonList({comparison, version}: ListProps): ReactElement {
    const {added, removed, installs, upgrades} = comparison;

    const effects: readonly string[] = [
        ...(installs
            ? [
                "The installation differs, so it runs again on the next deployment. The files that the earlier one "
                    + "produced are replaced. Volumes stay.",
            ]
            : []),
        ...(upgrades
            ? [
                "An upgrade procedure runs once on the next deployment while the application is stopped. Runtime "
                    + "cannot undo what it does to the data.",
            ]
            : []),
        ...(added.length > 0 ? [`New variables: ${added.map(nameVariable).join(", ")}.`] : []),
        ...(removed.length > 0
            ? [
                `Variables that no longer exist: ${removed.map(nameVariable).join(", ")}. Values that were set for `
                    + "them stay but have no effect.",
            ]
            : []),
    ];

    return (
        <section aria-label={`What v${version} changes`}>
            <h3 className="mb-1 font-semibold">What to expect</h3>
            {effects.length === 0 && (
                <p className="text-ink-soft">No installation, upgrade procedure, or variable differs.</p>
            )}
            <ul className="border-t border-edge empty:hidden">
                {effects.map(effect => (
                    <li key={effect} className="border-b border-rule py-2 break-words">{effect}</li>
                ))}
            </ul>
        </section>
    );
}

interface PinProps {
    readonly pin: Pin;
    /** The scope whose own configuration names the version. Undefined when it is inherited. */
    readonly place: Omit<UpgradePlace, "version"> | undefined;
}

/** Names the template that a workload uses, and offers to move to another version where that can be done. */
export function TemplatePin({pin: {id: templateId, version}, place}: PinProps): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {data} = useQuery(templateQuery(id, templateId));
    const [open, setUpgradeOpen] = useState(false);

    if (data === undefined) {
        return <span>A template, version {version}</span>;
    }

    const newer: boolean = data.latestVersion > version;

    return (
        <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
            <Link
                to="/$workspace/templates/$templateId/$view"
                params={{workspace: slug, templateId, view: "definition"}}
                search={previous => ({env: previous.env, version})}
                className="inline-flex items-center gap-1.5 font-medium underline decoration-edge underline-offset-3"
            >
                <Icon name="template" size={14} />
                {data.name} v{version}
            </Link>
            {newer && <span className="text-ink-soft">v{data.latestVersion} is available</span>}
            {place !== undefined && data.latestVersion > 1 && can("config.write", place) && (
                <Button small tone={newer ? "plain" : "quiet"} onClick={() => setUpgradeOpen(true)}>
                    {newer ? "Upgrade" : "Change version"}
                </Button>
            )}
            {open && place !== undefined && (
                <UpgradeDialog template={data} place={{...place, version}} onClose={() => setUpgradeOpen(false)} />
            )}
        </span>
    );
}
