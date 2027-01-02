import {queryOptions, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, collect, unwrap, type Schema} from "@/api/client";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {DataTable} from "@/ui/data-table";
import {Item} from "@/ui/menu";
import {Empty, Failure, Pending} from "@/ui/notice";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {CreateDialog, EditDialog, RemoveDialog} from "./quota-dialogs";
import {quotaPrincipal, quotaResourceLabel, quotaScope, quotaValue, scopeOptions} from "./quota-text";
import {QuotaUsage} from "./quota-usage";

type Quota = Schema<"Quota">;

function quotasQuery(workspaceId: string) {
    return queryOptions({
        queryKey: [workspaceId, "quota"],
        queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/workspaces/{workspaceId}/quotas", {
            signal,
            params: {path: {workspaceId}, query: {limit: 200, cursor}},
        }))),
    });
}

type Intent =
    | {readonly kind: "create"}
    | {readonly kind: "edit" | "remove"; readonly quota: Quota};

function describeHolder({principalKind, principalId, principalName}: Quota): string {
    return quotaPrincipal(principalKind, principalId, principalName);
}

export function QuotaPage(): ReactElement {
    const workspace: Workspace = useWorkspace();
    const quotas = useQuery(quotasQuery(workspace.id));
    const [intent, setDialogIntent] = useState<Intent>();
    const [search, setSearchText] = useState("");
    const scopes = scopeOptions(workspace.tree);

    if (quotas.error !== null) {
        return <Failure error={quotas.error} subject="quotas" retry={() => void quotas.refetch()} />;
    }

    if (quotas.data === undefined) {
        return <Pending />;
    }

    const create: ReactElement = (
        <Button tone="primary" icon="add" onClick={() => setDialogIntent({kind: "create"})}>New quota</Button>
    );

    const matches: readonly Quota[] = quotas.data.filter(quota => [
        quotaScope(quota.scopePath), describeHolder(quota), quotaResourceLabel(quota.resource),
    ].join(" ").toLowerCase().includes(search.trim().toLowerCase()));

    function close(): void {
        setDialogIntent(undefined);
    }

    return (
        <>
            <p className="mb-3 max-w-2xl text-ink-soft">
                Quotas limit what people and tokens may create. Where several apply, the one with the least room left
                decides.
            </p>
            {quotas.data.length === 0
                ? (
                    <Empty title="No quotas" action={create}>
                        Nothing is limited yet. A quota can apply to the workspace, a group, or an application.
                    </Empty>
                )
                : (
                    <>
                        <Toolbar label="Quotas" actions={create}>
                            <SearchField label="Find a quota" value={search} onChange={setSearchText} />
                        </Toolbar>
                        <DataTable
                            label="Quotas"
                            rows={matches}
                            identify={quota => quota.id}
                            describe={quota => `${quotaResourceLabel(quota.resource)} quota`}
                            order="where"
                            columns={[
                                {
                                    key: "where",
                                    label: "Where",
                                    sort: quota => quotaScope(quota.scopePath),
                                    render: quota => quotaScope(quota.scopePath) === "/"
                                        ? "Whole workspace"
                                        : quota.scopePath,
                                },
                                {key: "holder", label: "For", sort: describeHolder, render: describeHolder},
                                {
                                    key: "resource",
                                    label: "Resource",
                                    sort: quota => quotaResourceLabel(quota.resource),
                                    render: quota => quotaResourceLabel(quota.resource),
                                },
                                {
                                    key: "limit",
                                    label: "Limit",
                                    numeric: true,
                                    sort: quota => quota.limit,
                                    render: quota => quotaValue(quota.unit, quota.limit),
                                },
                            ]}
                            menu={quota => (
                                <>
                                    <Item onSelect={() => setDialogIntent({kind: "edit", quota})}>Change limit</Item>
                                    <Item
                                        danger
                                        icon="remove"
                                        onSelect={() => setDialogIntent({kind: "remove", quota})}
                                    >
                                        Delete
                                    </Item>
                                </>
                            )}
                        />
                    </>
                )}
            <QuotaUsage scopes={scopes} />
            {intent?.kind === "create" && <CreateDialog scopes={scopes} onClose={close} />}
            {intent?.kind === "edit" && <EditDialog quota={intent.quota} onClose={close} />}
            {intent?.kind === "remove" && <RemoveDialog quota={intent.quota} onClose={close} />}
        </>
    );
}
