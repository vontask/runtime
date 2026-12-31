import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, type Schema, unwrap} from "@/api/client";
import {panelImportItemsQuery, panelImportQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Field, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

type PanelImport = Schema<"PanelImport">;
type PanelImportItem = Schema<"PanelImportItem">;
type ItemStatus = PanelImportItem["status"];

function importTone(state: PanelImport["state"]): "settled" | "moving" | "failed" {
    switch (state) {
        case "succeeded":
            return "settled";
        case "failed":
            return "failed";
        default:
            return "moving";
    }
}

function itemTone(status: ItemStatus): "settled" | "moving" | "warning" | "failed" | "idle" {
    switch (status) {
        case "applied":
            return "settled";
        case "planned":
            return "moving";
        case "unsupported":
            return "warning";
        case "failed":
            return "failed";
        default:
            return "idle";
    }
}

export function PanelImportPage(): ReactElement {
    const {id: workspaceId, slug} = useWorkspace();
    const {importId = ""} = useParams({strict: false});
    const imported = useQuery(panelImportQuery(workspaceId, importId));
    const items = useQuery(panelImportItemsQuery(workspaceId, importId));
    const [status, setStatus] = useState<"all" | ItemStatus>("all");
    const client = useQueryClient();
    const announce = useToast();

    const action = useMutation({
        mutationFn: (kind: "execute" | "retry") => unwrap(kind === "execute"
            ? api.POST("/workspaces/{workspaceId}/panel-imports/{panelImportId}/execute", {
                params: {path: {workspaceId, panelImportId: importId}},
            })
            : api.POST("/workspaces/{workspaceId}/panel-imports/{panelImportId}/retry", {
                params: {path: {workspaceId, panelImportId: importId}},
            })),
        onSuccess: (_result, kind) => {
            announce(kind === "execute" ? "Import execution queued." : "Import queued to resume.");
            void client.invalidateQueries({queryKey: [workspaceId, "panel_import", importId]});
            void client.invalidateQueries({queryKey: [workspaceId, "panel_import", "list"]});
        },
    });

    if (imported.error !== null && imported.data === undefined) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure error={imported.error} subject="this panel import" retry={imported.refetch} />
            </div>
        );
    }

    if (imported.data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending rows={6} /></div>;
    }

    const plan = imported.data;
    const all = items.data ?? [];
    const visible = status === "all" ? all : all.filter(item => item.status === status);

    return (
        <Page
            title={plan.dryRun ? "Panel import plan" : "Panel import"}
            trail={(
                <Link
                    to="/$workspace/panels"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    className="hover:text-ink hover:underline"
                >
                    Panel imports
                </Link>
            )}
            summary={(
                <>
                    <span className="mr-2 font-mono text-code">{plan.id}</span>
                    <Status tone={importTone(plan.state)}>{plan.state}</Status>
                    {plan.dryRun && (
                        <span className="ml-2 text-ink-mute">Dry run: nothing was created in Runtime.</span>
                    )}
                </>
            )}
            actions={(
                <>
                    {plan.dryRun && plan.state === "succeeded" && (
                        <Button
                            tone="primary"
                            icon="start"
                            busy={action.isPending && action.variables === "execute"}
                            onClick={() => action.mutate("execute")}
                        >
                            Execute import
                        </Button>
                    )}
                    {plan.state === "failed" && (
                        <Button
                            tone="primary"
                            icon="restart"
                            busy={action.isPending && action.variables === "retry"}
                            onClick={() => action.mutate("retry")}
                        >
                            Retry
                        </Button>
                    )}
                </>
            )}
        >
            <dl className="grid gap-4 border-y border-rule py-4 sm:grid-cols-2 lg:grid-cols-4">
                <Fact label="Provider" value={plan.provider} />
                <Fact label="Connection" value={plan.connectionId} mono />
                <Fact label="Destination scope" value={plan.scopeId} mono />
                <Fact label="Environment" value={plan.environmentId} mono />
                <Fact label="Created" value={<Moment at={plan.createdAt} />} />
                <Fact
                    label="Started"
                    value={plan.startedAt === undefined ? "Not yet" : <Moment at={plan.startedAt} />}
                />
                <Fact
                    label="Finished"
                    value={plan.finishedAt === undefined ? "Not yet" : <Moment at={plan.finishedAt} />}
                />
                <Fact label="Author" value={plan.author.name} />
            </dl>

            <div className="mt-5 flex flex-wrap gap-x-6 gap-y-2 text-ink-soft">
                <Count value={plan.total} label="items" />
                <Count value={plan.planned} label="planned" />
                <Count value={plan.applied} label="applied" />
                <Count value={plan.skipped} label="skipped" />
                <Count value={plan.unsupported} label="unsupported" />
                <Count value={plan.failed} label="failed" />
            </div>

            {plan.code !== undefined && (
                <div className="mt-4 max-w-3xl">
                    <Callout tone="warning">
                        <span className="font-mono text-code">{plan.code}</span>
                        {plan.message !== undefined && <> — {plan.message}</>}
                    </Callout>
                </div>
            )}

            {action.error !== null && (
                <div className="mt-4 max-w-3xl"><Refusal error={action.error} /></div>
            )}

            <div className="mt-6 max-w-xl">
                <Callout>
                    The source panel is only read. Executing creates definitions and needs a recent sign-in, and the
                    governance gate applies. Data, backups, schedules, and databases are not copied.
                </Callout>
            </div>

            <Section
                title="Items"
                note="Every panel object, variable, permission, and unsupported item found by the survey.
                    Values and credentials are never shown."
                actions={(
                    <div className="w-52">
                        <Field label="Status">
                            {links => (
                                <Select
                                    {...links}
                                    value={status}
                                    onChange={event => setStatus(event.target.value as typeof status)}
                                >
                                    <option value="all">Every status</option>
                                    <option value="planned">Planned</option>
                                    <option value="applied">Applied</option>
                                    <option value="skipped">Skipped</option>
                                    <option value="unsupported">Unsupported</option>
                                    <option value="failed">Failed</option>
                                </Select>
                            )}
                        </Field>
                    </div>
                )}
            >
                {items.error !== null && items.data === undefined && (
                    <Failure error={items.error} subject="the import items" retry={items.refetch} />
                )}
                {items.data === undefined && items.error === null && <Pending rows={6} />}
                {items.data !== undefined && visible.length === 0 && (
                    <p className="py-6 text-ink-soft">No item has this status.</p>
                )}
                {visible.length > 0 && (
                    <Ledger
                        label="Panel import items"
                        columns={["Kind", "Source", "Action", "Status", "Target", "Message"]}
                    >
                        {visible.map(item => (
                            <tr key={item.id}>
                                <Cell>{item.kind}</Cell>
                                <Cell>
                                    <span className="font-medium break-words">{item.sourceName || item.sourceId}</span>
                                    <span className="block font-mono text-note text-ink-mute break-all">
                                        {item.sourceId}
                                    </span>
                                    {Object.keys(item.details).length > 0 && (
                                        <details className="mt-1">
                                            <summary className="cursor-pointer text-note text-ink-soft">Details</summary>
                                            <pre className={"mt-1 max-h-64 overflow-auto rounded-xs bg-sunk p-2 "
                                                + "font-mono text-note whitespace-pre-wrap"}>
                                                {JSON.stringify(item.details, null, 2)}
                                            </pre>
                                        </details>
                                    )}
                                </Cell>
                                <Cell label="Action">{item.action}</Cell>
                                <Cell label="Status">
                                    <Status tone={itemTone(item.status)}>{item.status}</Status>
                                </Cell>
                                <Cell label="Target">
                                    {item.targetKind === "" ? "—" : item.targetKind}
                                    {item.targetId !== undefined && (
                                        <span className="block font-mono text-note text-ink-mute">{item.targetId}</span>
                                    )}
                                </Cell>
                                <Cell label="Message"><span className="break-words">{item.message}</span></Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
            </Section>
        </Page>
    );
}

interface FactProps {
    readonly label: string;
    readonly value: ReactElement | string;
    readonly mono?: boolean;
}

function Fact({label, value, mono = false}: FactProps): ReactElement {
    return (
        <div>
            <dt className="text-note text-ink-mute">{label}</dt>
            <dd className={`mt-0.5 break-words ${mono && typeof value === "string" ? "font-mono text-code" : ""}`}>
                {value}
            </dd>
        </div>
    );
}

function Count({value, label}: {readonly value: number; readonly label: string}): ReactElement {
    return (
        <span>
            <strong className="font-semibold text-ink">{value}</strong> {label}
        </span>
    );
}
