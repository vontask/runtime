import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {bulkOperationQuery, bulkOperationsQuery, bulkResultsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Dialog, Form} from "@/ui/dialog";
import {Choice, Select} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {useSettled} from "@/ui/settled";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {assessOperation, describeSelection, RESULTS, VERBS} from "./bulk-text";

type Operation = Schema<"BulkOperation">;
type ResultState = Schema<"BulkResultState">;

function nameOperation({action, counts}: Operation): string {
    return `${VERBS[action]} ${countNoun(counts.total, "instance")}`;
}

/** How far an operation is. Counts that are zero are left out, because most of them usually are. */
function CountLine({counts}: Pick<Operation, "counts">): ReactElement {
    const done: number = counts.total - counts.pending - counts.running - counts.cancelled;

    const rest = (["failed", "refused", "skipped", "cancelled"] as const).filter(state => counts[state] > 0);

    return (
        <span className="inline-flex flex-wrap items-center gap-x-3">
            <span>{done} of {counts.total} done</span>
            {rest.map(state => (
                <Status key={state} tone={RESULTS[state].tone}>
                    {counts[state]} {RESULTS[state].label.toLowerCase()}
                </Status>
            ))}
        </span>
    );
}

type Filter = "all" | "open" | "failed";

const FILTERS: readonly {readonly value: Filter; readonly label: string}[] = [
    {value: "all", label: "All"},
    {value: "open", label: "Unfinished"},
    {value: "failed", label: "With failures"},
];

function matchFilter({state, counts}: Operation, filter: Filter): boolean {
    switch (filter) {
        case "all":
            return true;
        case "open":
            return state === "running" || state === "paused";
        case "failed":
            return counts.failed + counts.refused > 0;
    }
}

export function BulksPage(): ReactElement {
    const {id, slug} = useWorkspace();
    const operations = useInfiniteQuery(bulkOperationsQuery(id));
    const items: readonly Operation[] = operations.data?.pages.flatMap(page => page.items) ?? [];

    const [filter, setFilter] = useState<Filter>("all");
    const shown: readonly Operation[] = items.filter(operation => matchFilter(operation, filter));

    const columns: readonly Column<Operation>[] = [
        {
            key: "action",
            label: "Action",
            sort: nameOperation,
            render: operation => (
                <Link
                    to="/$workspace/bulk-operations/$bulkId"
                    params={{workspace: slug, bulkId: operation.id}}
                    search={previous => ({env: previous.env})}
                    className="font-medium decoration-edge underline-offset-3 hover:underline"
                >
                    {nameOperation(operation)}
                </Link>
            ),
        },
        {
            key: "state",
            label: "State",
            sort: operation => assessOperation(operation).label,
            render: operation => {
                const {tone, label} = assessOperation(operation);

                return <Status tone={tone}>{label}</Status>;
            },
        },
        {key: "progress", label: "Progress", render: ({counts}) => <CountLine counts={counts} />},
        {key: "where", label: "Where", render: ({selection}) => describeSelection(selection)},
        {key: "author", label: "Started by", sort: ({author}) => author.name, render: ({author}) => author.name},
        {
            key: "started",
            label: "Started",
            sort: ({createdAt}) => createdAt,
            render: ({createdAt}) => <Moment at={createdAt} />,
        },
    ];

    return (
        <Page title="Bulk actions">
            {operations.error !== null && (
                <Failure error={operations.error} subject="the bulk actions" retry={operations.refetch} />
            )}
            {operations.isPending && <Pending />}
            {operations.isSuccess && items.length === 0 && (
                <Empty title="No bulk actions yet">
                    Choose several instances to start, stop, or restart them together. Their progress then appears here.
                </Empty>
            )}
            {items.length > 0 && (
                <Toolbar label="Filters">
                    <Choice label="Show" value={filter} options={FILTERS} onChange={setFilter} />
                </Toolbar>
            )}
            {items.length > 0 && shown.length === 0 && (
                <Empty
                    title="No bulk action matches"
                    action={<Button onClick={() => setFilter("all")}>Clear filters</Button>}
                />
            )}
            {shown.length > 0 && (
                <DataTable
                    label="Bulk actions"
                    rows={shown}
                    identify={({id: bulkId}) => bulkId}
                    describe={nameOperation}
                    order="-started"
                    columns={columns}
                />
            )}
            <More query={operations} />
        </Page>
    );
}

export function BulkPage(): ReactElement {
    const {id, slug} = useWorkspace();
    const {bulkId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(bulkOperationQuery(id, bulkId));

    if (error !== null && data === undefined) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure error={error} subject="this bulk action" retry={refetch} />
            </div>
        );
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    const {tone, label} = assessOperation(data);
    const {selection, createdAt, author, originId, batchSize, parallel, failureLimit} = data;

    return (
        <Page
            title={nameOperation(data)}
            crumbs={[]}
            summary={(
                <>
                    <span role="status" className="flex flex-wrap items-center gap-x-4 gap-y-1">
                        <Status tone={tone}>{label}</Status>
                        <CountLine counts={data.counts} />
                    </span>
                    <span className="mt-1 block">
                        {describeSelection(selection)}. Started <Moment at={createdAt} /> by {author.name}. Batches
                        of {batchSize}, {parallel} at once, pausing after more than{" "}
                        {countNoun(failureLimit, "failure")}.
                    </span>
                    {originId !== undefined && (
                        <Link
                            to="/$workspace/bulk-operations/$bulkId"
                            params={{workspace: slug, bulkId: originId}}
                            search={previous => ({env: previous.env})}
                            className="underline decoration-edge underline-offset-3 hover:text-ink"
                        >
                            Repeats what failed in an earlier bulk action
                        </Link>
                    )}
                </>
            )}
            actions={<BulkControls key={data.id} operation={data} />}
        >
            {data.incomplete && (
                <div className="mb-4">
                    <Callout>
                        The selection also held instances that its author could not see. Nothing happened to them.
                    </Callout>
                </div>
            )}
            <ResultList bulkId={data.id} />
        </Page>
    );
}

function BulkControls({operation}: {readonly operation: Operation}): ReactElement {
    const {id: bulkId, state, counts} = operation;
    const {id, slug} = useWorkspace();
    const [cancelling, setCancelOpen] = useState(false);
    const [key] = useState(createKey);
    const client = useQueryClient();
    const announce = useToast();
    const navigate = useNavigate();
    const path = {workspaceId: id, bulkId};

    const change = useMutation({
        mutationFn: (action: "pause" | "resume" | "cancel") =>
            unwrap(api.POST(`/workspaces/{workspaceId}/bulk-operations/{bulkId}/${action}`, {params: {path}})),
        onSuccess: () => setCancelOpen(false),
        onError: (error, action) => action !== "cancel" && announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "bulk_operation"]}),
    });

    const repetition = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/bulk-operations/{bulkId}/retry", {
            params: {path, header: {"Idempotency-Key": key}},
        })),
        onSuccess: next => navigate({
            to: "/$workspace/bulk-operations/$bulkId",
            params: {workspace: slug, bulkId: next.id},
            search: previous => ({env: previous.env}),
        }),
        onError: error => announce(error.message, true),
    });

    const ended: boolean = state === "finished" || state === "cancelled";

    return (
        <>
            {state === "running" && (
                <Button busy={change.isPending} onClick={() => change.mutate("pause")}>Pause</Button>
            )}
            {state === "paused" && (
                <Button tone="primary" busy={change.isPending} onClick={() => change.mutate("resume")}>Resume</Button>
            )}
            {!ended && <Button tone="danger" onClick={() => setCancelOpen(true)}>Cancel the rest</Button>}
            {ended && counts.failed > 0 && (
                <Button icon="restart" busy={repetition.isPending} onClick={() => repetition.mutate()}>
                    Repeat {counts.failed} failed
                </Button>
            )}
            {cancelling && (
                <Dialog open title="Cancel the rest?" onClose={() => setCancelOpen(false)}>
                    <Form
                        action="Cancel the rest"
                        tone="danger"
                        dismissal="Go back"
                        busy={change.isPending}
                        error={change.error}
                        onSubmit={() => change.mutate("cancel")}
                        onCancel={() => setCancelOpen(false)}
                    >
                        <p>
                            {countNoun(counts.pending, "waiting instance")} will be left alone. Work that has already
                            begun is finished, and nothing is undone.
                        </p>
                    </Form>
                </Dialog>
            )}
        </>
    );
}

function ResultList({bulkId}: {readonly bulkId: string}): ReactElement {
    const {id, slug, findEnvironment} = useWorkspace();
    const [state, setResultState] = useState<ResultState>();
    const [text, setSearchText] = useState("");
    const search: string = useSettled(text.trim());

    const results = useInfiniteQuery(bulkResultsQuery(id, bulkId, {
        state,
        search: search === "" ? undefined : search,
    }));

    if (results.error !== null) {
        return <Failure error={results.error} subject="the results" retry={results.refetch} />;
    }

    const items = results.data?.pages.flatMap(page => page.items);

    return (
        <>
            <Toolbar label="Filters for the results">
                <SearchField
                    label="Find an instance by name"
                    placeholder="Search instances"
                    value={text}
                    onChange={setSearchText}
                />
                <Select
                    aria-label="Result"
                    className="w-44!"
                    value={state ?? ""}
                    onChange={event => setResultState((event.target.value || undefined) as ResultState | undefined)}
                >
                    <option value="">All results</option>
                    {Object.entries(RESULTS).map(([key, {label}]) => <option key={key} value={key}>{label}</option>)}
                </Select>
            </Toolbar>
            {items === undefined && <Pending />}
            {items?.length === 0 && (
                <Empty
                    title={search === "" && state === undefined ? "No results yet" : "No instance matches"}
                    action={(search !== "" || state !== undefined) && (
                        <Button
                            onClick={() => {
                                setSearchText("");
                                setResultState(undefined);
                            }}
                        >
                            Clear filters
                        </Button>
                    )}
                >
                    Each instance appears here with what happened to it.
                </Empty>
            )}
            {items !== undefined && items.length > 0 && (
                <Ledger label="Results" columns={["Instance", "Result", "Application", "Environment", ""]}>
                    {items.map(result => (
                        <tr key={result.instanceId}>
                            <Cell>
                                <Link
                                    to="/$workspace/instances/$instanceId"
                                    params={{workspace: slug, instanceId: result.instanceId}}
                                    search={previous => ({env: previous.env})}
                                    className="font-medium decoration-edge underline-offset-3 hover:underline"
                                >
                                    {result.name}
                                </Link>
                            </Cell>
                            <Cell label="Result">
                                <Status tone={RESULTS[result.state].tone}>{RESULTS[result.state].label}</Status>
                                {result.error !== undefined && (
                                    <span className="block max-w-sm text-note text-ink-soft">{result.error.message}</span>
                                )}
                            </Cell>
                            <Cell label="Application">
                                <ScopeLink scopeId={result.applicationId} environmentId={result.environmentId} />
                            </Cell>
                            <Cell label="Environment">{findEnvironment(result.environmentId)?.name}</Cell>
                            <Cell>
                                {result.operationId !== undefined && (
                                    <Link
                                        to="/$workspace/operations/$operationId"
                                        params={{workspace: slug, operationId: result.operationId}}
                                        search={previous => ({env: previous.env})}
                                        className="text-note text-ink-soft underline decoration-edge underline-offset-3 hover:text-ink"
                                    >
                                        Follow
                                    </Link>
                                )}
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            <More query={results} label="Load more" />
        </>
    );
}
