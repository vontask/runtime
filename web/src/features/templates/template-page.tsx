import {useQuery} from "@tanstack/react-query";
import {Link, useParams, useSearch} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {templateQuery, templateUsesQuery, templateVersionQuery, templateVersionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button, buttonClass} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Digest} from "@/ui/copy";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {ViewTabs} from "@/ui/view-tabs";

import {DefinitionView} from "./definition-view";
import {FindingList} from "./finding-list";
import {useParents} from "./scope-field";
import {TemplateMenu} from "./template-menu";
import {UpgradeDialog, type UpgradePlace} from "./upgrade-dialog";

type Template = Schema<"Template">;

const VIEWS = [["definition", "Definition"], ["versions", "Versions"], ["uses", "Used by"]] as const;

type TemplateView = typeof VIEWS[number][0];

export function TemplatePage(): ReactElement {
    const {id} = useWorkspace();
    const {templateId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(templateQuery(id, templateId));

    if (error !== null && data === undefined) {
        return <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this template" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending rows={6} /></div>;
    }

    return <TemplateContent key={data.id} template={data} />;
}

interface ViewProps {
    readonly template: Template;
}

function TemplateContent({template}: ViewProps): ReactElement {
    const {slug} = useWorkspace();
    const {view: segment} = useParams({strict: false});
    const {name, description, scopeId, archivedAt, id: templateId} = template;
    const view: TemplateView = VIEWS.find(([key]) => key === segment)?.[0] ?? "definition";
    const usable: boolean = useParents(scopeId).length > 0 && archivedAt === undefined;

    return (
        <Page
            title={name}
            trail={(
                <Link
                    to="/$workspace/templates"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    className="hover:text-ink hover:underline"
                >
                    Templates
                </Link>
            )}
            summary={(
                <>
                    {description !== "" && <p className="break-words whitespace-pre-line">{description}</p>}
                    <p className="text-ink-mute">Belongs to <ScopeLink scopeId={scopeId} /></p>
                </>
            )}
            actions={(
                <>
                    <TemplateMenu template={template} />
                    {usable && (
                        <Link
                            to="/$workspace/templates/$templateId/apply"
                            params={{workspace: slug, templateId}}
                            search={previous => ({env: previous.env})}
                            className={buttonClass("primary")}
                        >
                            Create application
                        </Link>
                    )}
                </>
            )}
            tabs={(
                <ViewTabs
                    label="Template"
                    tabs={VIEWS.map(([key, label]) => ({
                        key,
                        label,
                        selected: key === view,
                        link: {
                            to: "/$workspace/templates/$templateId/$view",
                            params: {workspace: slug, templateId, view: key},
                        },
                    }))}
                />
            )}
        >
            {archivedAt !== undefined && (
                <div className="mb-5">
                    <Callout>
                        This template was archived <Moment at={archivedAt} />. Applications that use it keep working,
                        but no other application can start to use it.
                    </Callout>
                </div>
            )}
            {view === "definition" && <VersionView template={template} />}
            {view === "versions" && <VersionList template={template} />}
            {view === "uses" && <UseList template={template} />}
        </Page>
    );
}

function VersionView({template: {id: templateId, latestVersion}}: ViewProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {version = latestVersion} = useSearch({strict: false});
    const {data, error, refetch} = useQuery(templateVersionQuery(id, templateId, version));

    if (error !== null) {
        return <Failure error={error} subject={`version ${version}`} retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending rows={6} label="Loading the version" />;
    }

    const {definition = {}, report = [], note = "", origin, author, createdAt, digest} = data;
    const altered: boolean = report.some(({outcome}) => outcome !== "converted");

    return (
        <>
            <div className="mb-7 flex flex-wrap items-baseline gap-x-5 gap-y-1 border-y border-rule py-3">
                <h2 className="text-lead font-semibold">Version {version}</h2>
                <span className="text-ink-soft">
                    <Moment at={createdAt} /> by {author.name}
                    {origin !== undefined && `, imported from an Egg (${origin})`}
                </span>
                <Digest value={digest} />
                {version < latestVersion && (
                    <Link
                        to="/$workspace/templates/$templateId/$view"
                        params={{workspace: slug, templateId, view: "definition"}}
                        search={previous => ({env: previous.env})}
                        className="text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                    >
                        Show the newest version
                    </Link>
                )}
                {note !== "" && <p className="basis-full break-words">{note}</p>}
            </div>
            <DefinitionView definition={definition} />
            {report.length > 0 && (
                <Section
                    title="Import report"
                    note={altered
                        ? "What became of each part of the Egg when it was imported."
                        : "Every part of the Egg behaves as it did before."}
                >
                    <div className="mt-3"><FindingList report={report} /></div>
                </Section>
            )}
            <details className="mt-9">
                <summary className="w-fit text-ink-soft hover:text-ink">Show the definition as JSON</summary>
                <div className="mt-2">
                    <CodeView label="Definition" path="template.json" value={JSON.stringify(definition, null, 2)} />
                </div>
            </details>
        </>
    );
}

function VersionList({template: {id: templateId, latestVersion}}: ViewProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {data, error, refetch} = useQuery(templateVersionsQuery(id, templateId));

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="the versions" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending label="Loading versions" />;
    }

    return (
        <Ledger label="Versions" columns={["Version", "What changed", "Published", "Digest"]}>
            {data.map(({version, note = "", origin, author, createdAt, digest}) => (
                <tr key={version}>
                    <Cell>
                        <Link
                            to="/$workspace/templates/$templateId/$view"
                            params={{workspace: slug, templateId, view: "definition"}}
                            search={previous => ({env: previous.env, version})}
                            className="font-mono text-code font-semibold decoration-edge underline-offset-3 hover:underline"
                        >
                            v{version}
                        </Link>
                        {version === latestVersion && <span className="ml-2 text-note text-ink-mute">Newest</span>}
                    </Cell>
                    <Cell label="What changed">
                        {note !== "" && <span className="break-words">{note}</span>}
                        {note === "" && (
                            <span className="text-ink-mute">
                                {origin === undefined ? "No note" : `Imported from an Egg (${origin})`}
                            </span>
                        )}
                    </Cell>
                    <Cell label="Published"><Moment at={createdAt} /> by {author.name}</Cell>
                    <Cell label="Digest"><Digest value={digest} /></Cell>
                </tr>
            ))}
        </Ledger>
    );
}

function UseList({template}: ViewProps): ReactElement {
    const {id, can, findEnvironment} = useWorkspace();
    const {id: templateId, latestVersion, name} = template;
    const {data, error, refetch} = useQuery(templateUsesQuery(id, templateId));
    const [chosen, setChosenPlace] = useState<UpgradePlace>();

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="where this template is used" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending label="Loading uses" />;
    }

    if (data.length === 0) {
        return (
            <Empty title="Nothing uses this template yet">
                Applications and groups appear here once a configuration that uses {name} has been published.
            </Empty>
        );
    }

    return (
        <>
            <p className="mb-3 max-w-2xl text-ink-soft">
                A new version changes nothing by itself. Each application and group keeps the version it uses until
                somebody publishes a change to another one.
            </p>
            <Ledger label="Used by" columns={["Application or group", "Environment", "Version", ""]}>
                {data.map(({entryId, scopeId, environmentId, version}) => (
                    <tr key={entryId}>
                        <Cell><ScopeLink scopeId={scopeId} environmentId={environmentId} /></Cell>
                        <Cell label="Environment">
                            {environmentId === undefined
                                ? "All environments"
                                : findEnvironment(environmentId)?.name ?? "A removed environment"}
                        </Cell>
                        <Cell label="Version">
                            <span className="font-mono text-code">v{version}</span>
                            {version < latestVersion && (
                                <span className="ml-2 text-ink-soft">v{latestVersion} is available</span>
                            )}
                        </Cell>
                        <Cell>
                            {latestVersion > 1 && can("config.write", {scopeId, environmentId}) && (
                                <Button
                                    small
                                    tone={version < latestVersion ? "plain" : "quiet"}
                                    onClick={() => setChosenPlace({scopeId, environmentId, version})}
                                >
                                    {version < latestVersion ? "Upgrade" : "Change version"}
                                </Button>
                            )}
                        </Cell>
                    </tr>
                ))}
            </Ledger>
            {chosen !== undefined && (
                <UpgradeDialog template={template} place={chosen} onClose={() => setChosenPlace(undefined)} />
            )}
        </>
    );
}
