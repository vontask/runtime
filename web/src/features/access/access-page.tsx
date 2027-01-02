import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {useRouterState} from "@tanstack/react-router";
import {useMemo, useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {
    accessOverviewQuery,
    accessSummaryQuery,
    instancesQuery,
    membersQuery,
    rolesQuery,
    selfAccessQuery,
} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {More} from "@/ui/ledger";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {ViewTabs} from "@/ui/view-tabs";

import {EMPTY_FILTER, toFilter, type FilterState} from "./access-filter";
import {AccessFilters} from "./access-filters";
import {AccessSummary} from "./access-summary";
import {BulkDialog} from "./bulk-dialog";
import {ExportButton} from "./export-button";
import {FindingsTable} from "./findings-table";

type Finding = Schema<"AccessFinding">;

export function AccessPage(): ReactElement {
    const {id, slug, holds, environments, tree} = useWorkspace();
    const pathname: string = useRouterState({select: state => state.location.pathname});
    const self: boolean = pathname.endsWith("/access/self");
    const manages: boolean = holds("access.manage") || holds("audit.read");
    const [filters, setFilters] = useState<FilterState>(EMPTY_FILTER);
    const [bulkOpen, setBulkOpen] = useState(false);
    const [search, setSearchText] = useState("");
    const filter = toFilter(filters);

    const members = useQuery({...membersQuery(id), enabled: holds("access.manage")});
    const roles = useQuery({...rolesQuery(id), enabled: holds("access.manage")});
    const instances = useQuery({...instancesQuery(id), enabled: holds("instance.read")});
    const summary = useQuery({...accessSummaryQuery(id), enabled: manages && !self});

    const findings = useInfiniteQuery({
        ...accessOverviewQuery(id, filter), enabled: manages && !self,
    });

    const selfFindings = useInfiniteQuery({...selfAccessQuery(id, filter), enabled: self});

    const active = self ? selfFindings : findings;
    const items: readonly Finding[] = active.data?.pages.flatMap(page => page.items) ?? [];

    const scopes = useMemo(
        () => [...tree.nodes.values()].sort((left, right) => left.scope.path.localeCompare(right.scope.path)),
        [tree.nodes],
    );

    const instanceList: readonly Schema<"Instance">[] = instances.data ?? [];

    const tabs = (
        <ViewTabs
            label="Access"
            tabs={[
                {
                    key: "overview",
                    label: "Overview",
                    selected: !self,
                    link: {to: "/$workspace/access", params: {workspace: slug}},
                },
                {
                    key: "self",
                    label: "My access",
                    selected: self,
                    link: {to: "/$workspace/access/$view", params: {workspace: slug, view: "self"}},
                },
            ]}
        />
    );

    return (
        <Page
            title="Access review"
            tabs={tabs}
            summary={self
                ? "What you can do in this workspace, where, and why. Group names you cannot read stay hidden."
                : "Who can do what, where, and why."}
            actions={!self && manages && (
                <>
                    <ExportButton workspace={id} filter={filter} />
                    <Button tone="primary" icon="add" onClick={() => setBulkOpen(true)}>Change access</Button>
                </>
            )}
        >
            {!self && manages && summary.data !== undefined && <AccessSummary summary={summary.data} />}
            {!self && !manages && (
                <Callout tone="warning">
                    Seeing other people's access needs the Manage access permission or the Auditor role. Ask a
                    workspace administrator. Your own is under My access.
                </Callout>
            )}
            <AccessFilters
                value={filters}
                self={self}
                search={search}
                onSearch={setSearchText}
                onChange={next => setFilters(next)}
                members={holds("access.manage") ? members.data ?? [] : []}
                roles={roles.data?.items.filter(item => item.role === "custom") ?? []}
                scopes={scopes}
                instances={holds("instance.read") ? instanceList : []}
                environments={environments.map(item => ({id: item.id, name: item.name}))}
            />
            {self || manages ? (
                <section aria-label="Findings">
                    {active.error !== null && (
                        <Failure
                            error={active.error}
                            subject="access"
                            retry={() => active.refetch()}
                        />
                    )}
                    {active.isPending && <Pending />}
                    {!active.isPending && active.error === null && items.length === 0 && (
                        <Empty title={self ? "You have no access yet" : "Nothing matches these filters"}>
                            {self
                                ? "Nobody has given you a role here. A workspace administrator can."
                                : "Change or clear the filters to see more."}
                        </Empty>
                    )}
                    {items.length > 0 && <FindingsTable items={items} search={search} />}
                    {active.data !== undefined && active.data.pages.some(page => page.incomplete) && (
                        <p className="mt-3 text-note text-warn">
                            Some access is outside what you may inspect, or includes names you cannot see.
                        </p>
                    )}
                    <More query={active} label="Load more" />
                </section>
            ) : null}
            {bulkOpen && <BulkDialog onClose={() => setBulkOpen(false)} />}
        </Page>
    );
}
