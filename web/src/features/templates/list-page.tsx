import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {templatesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {buttonClass} from "@/ui/button";
import {Checkbox} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";

import {useParents} from "./scope-field";

type Template = Schema<"Template">;

export function ListPage(): ReactElement {
    const {id, slug, holds} = useWorkspace();
    const [archived, setArchivedShown] = useState(false);
    const {data, error, refetch} = useQuery(templatesQuery(id, archived));
    const templates: readonly Template[] = data ?? [];

    const actions: ReactElement | false = holds("config.write") && (
        <>
            <Link
                to="/$workspace/templates/new"
                params={{workspace: slug}}
                search={previous => ({env: previous.env})}
                className={buttonClass()}
            >
                New template
            </Link>
            <Link
                to="/$workspace/templates/import"
                params={{workspace: slug}}
                search={previous => ({env: previous.env})}
                className={buttonClass("primary")}
            >
                <Icon name="download" />
                Import an Egg
            </Link>
        </>
    );

    return (
        <Page
            title="Templates"
            summary={"A template describes a kind of application once, with variables for whatever differs. "
                + "Each application uses one exact version of it."}
            actions={templates.length > 0 && actions}
        >
            {error !== null && data === undefined && <Failure error={error} subject="templates" retry={refetch} />}
            {data === undefined && error === null && <Pending />}
            {data !== undefined && templates.length === 0 && (
                <Empty title="No templates" action={actions}>
                    Bring an Egg from Pterodactyl or Pelican, or write a template yourself. You can then create any
                    number of applications from it.
                </Empty>
            )}
            {templates.length > 0 && (
                <Ledger label="Templates" columns={["Name", "Belongs to", "Newest version", "Changed", ""]}>
                    {templates.map(template => <TemplateRow key={template.id} template={template} />)}
                </Ledger>
            )}
            {data !== undefined && (
                <div className="mt-4">
                    <Checkbox label="Show archived templates" checked={archived} onChange={setArchivedShown} />
                </div>
            )}
        </Page>
    );
}

function TemplateRow({template}: {readonly template: Template}): ReactElement {
    const {slug} = useWorkspace();
    const {id: templateId, name, description, scopeId, latestVersion, updatedAt, archivedAt} = template;
    const usable: boolean = useParents(scopeId).length > 0 && archivedAt === undefined;

    return (
        <tr>
            <Cell>
                <Link
                    to="/$workspace/templates/$templateId"
                    params={{workspace: slug, templateId}}
                    search={previous => ({env: previous.env})}
                    className="font-semibold break-words decoration-edge underline-offset-3 hover:underline"
                >
                    {name}
                </Link>
                {archivedAt !== undefined && <span className="ml-2 text-note text-ink-mute">Archived</span>}
                {description !== "" && (
                    <span className="line-clamp-2 max-w-xl text-note break-words text-ink-mute">{description}</span>
                )}
            </Cell>
            <Cell label="Belongs to"><ScopeLink scopeId={scopeId} /></Cell>
            <Cell label="Newest version"><span className="font-mono text-code">v{latestVersion}</span></Cell>
            <Cell label="Changed"><Moment at={updatedAt} /></Cell>
            <Cell>
                {usable && (
                    <Link
                        to="/$workspace/templates/$templateId/apply"
                        params={{workspace: slug, templateId}}
                        search={previous => ({env: previous.env})}
                        aria-label={`Create application from ${name}`}
                        className={buttonClass("quiet", true)}
                    >
                        Create application
                    </Link>
                )}
            </Cell>
        </tr>
    );
}
