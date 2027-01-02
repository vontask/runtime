import {useQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {templatesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button, buttonClass} from "@/ui/button";
import {DataTable} from "@/ui/data-table";
import {Choice} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {useParents} from "./scope-field";

type Template = Schema<"Template">;

const SHOWN = [{value: "active", label: "Active"}, {value: "archived", label: "With archived"}] as const;

export function ListPage(): ReactElement {
    const {id, slug, holds} = useWorkspace();
    const [archived, setArchivedShown] = useState(false);
    const {data, error, refetch} = useQuery(templatesQuery(id, archived));
    const templates: readonly Template[] = data ?? [];
    const [search, setSearch] = useState("");
    const navigate = useNavigate();
    const needle: string = search.trim().toLowerCase();

    function open(
        to: "/$workspace/templates/$templateId" | "/$workspace/templates/$templateId/apply",
        templateId: string,
    ): void {
        void navigate({to, params: {workspace: slug, templateId}, search: previous => ({env: previous.env})});
    }

    const shown: readonly Template[] = templates.filter(({name, description}) => [name, description]
        .some(text => text.toLowerCase().includes(needle)));

    const actions: ReactElement | false = holds("config.write") && (
        <>
            <Link
                to="/$workspace/templates/import"
                params={{workspace: slug}}
                search={previous => ({env: previous.env})}
                className={buttonClass()}
            >
                <Icon name="download" />
                Import an Egg
            </Link>
            <Link
                to="/$workspace/templates/new"
                params={{workspace: slug}}
                search={previous => ({env: previous.env})}
                className={buttonClass("primary")}
            >
                <Icon name="add" />
                New template
            </Link>
        </>
    );

    return (
        <Page
            title="Templates"
            actions={templates.length > 0 && actions}
        >
            {error !== null && data === undefined && <Failure error={error} subject="templates" retry={refetch} />}
            {data === undefined && error === null && <Pending />}
            {data !== undefined && templates.length === 0 && !archived && (
                <Empty title="No templates" action={actions}>
                    Bring an Egg from Pterodactyl or Pelican, or write a template yourself. You can then create any
                    number of applications from it.
                </Empty>
            )}
            {data !== undefined && (templates.length > 0 || archived) && (
                <>
                    <Toolbar label="Find templates">
                        <SearchField label="Search templates" placeholder="Name" value={search} onChange={setSearch} />
                        <Choice
                            label="Show"
                            value={archived ? "archived" : "active"}
                            options={SHOWN}
                            onChange={value => setArchivedShown(value === "archived")}
                        />
                    </Toolbar>
                    {shown.length === 0
                        ? (
                            <Empty
                                title="No templates match"
                                action={<Button onClick={() => setSearch("")}>Clear filters</Button>}
                            />
                        )
                        : (
                            <DataTable
                                label="Templates"
                                rows={shown}
                                columns={[
                                    {
                                        key: "name",
                                        label: "Name",
                                        sort: template => template.name,
                                        render: template => <TemplateName template={template} />,
                                    },
                                    {
                                        key: "place",
                                        label: "Belongs to",
                                        render: template => <ScopeLink scopeId={template.scopeId} />,
                                    },
                                    {
                                        key: "version",
                                        label: "Newest version",
                                        numeric: true,
                                        sort: template => template.latestVersion,
                                        render: template => `v${template.latestVersion}`,
                                    },
                                    {
                                        key: "changed",
                                        label: "Changed",
                                        above: "lg",
                                        sort: template => template.updatedAt,
                                        render: template => <Moment at={template.updatedAt} />,
                                    },
                                ]}
                                identify={template => template.id}
                                describe={template => template.name}
                                order="name"
                                menu={template => (
                                    <>
                                        <Item
                                            icon="right"
                                            onSelect={() => open("/$workspace/templates/$templateId", template.id)}
                                        >
                                            Open
                                        </Item>
                                        <CreateItem
                                            template={template}
                                            onSelect={() => open(
                                                "/$workspace/templates/$templateId/apply",
                                                template.id,
                                            )}
                                        />
                                    </>
                                )}
                            />
                        )}
                </>
            )}
        </Page>
    );
}

function TemplateName({template}: {readonly template: Template}): ReactElement {
    const {slug} = useWorkspace();
    const {id: templateId, name, description, archivedAt} = template;

    return (
        <>
            <Link
                to="/$workspace/templates/$templateId"
                params={{workspace: slug, templateId}}
                search={previous => ({env: previous.env})}
                data-resource
                className="font-medium break-words decoration-edge underline-offset-3 hover:underline"
            >
                {name}
            </Link>
            {archivedAt !== undefined && <span className="ml-2 text-note text-ink-mute">Archived</span>}
            {description !== "" && (
                <span className="line-clamp-1 max-w-xl text-note break-words text-ink-mute">{description}</span>
            )}
        </>
    );
}

interface CreateProps {
    readonly template: Template;
    readonly onSelect: () => void;
}

function CreateItem({template: {scopeId, archivedAt}, onSelect}: CreateProps): ReactElement | false {
    const usable: boolean = useParents(scopeId).length > 0 && archivedAt === undefined;

    return usable && <Item icon="add" onSelect={onSelect}>Create application</Item>;
}
