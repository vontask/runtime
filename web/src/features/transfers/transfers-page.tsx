import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {instancesQuery, transfersQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Digest} from "@/ui/copy";
import {DataTable, type Column} from "@/ui/data-table";
import {Select} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {TransferControls, TransferProgress, TransferStatus} from "./transfer-parts";
import {isMoving, nameTransfer} from "./transfer-text";

type Transfer = Schema<"Transfer">;
type End = Schema<"TransferEnd">;
type Filter = "unfinished" | "paused" | "completed" | "failed" | "cancelled";

const FILTERS: readonly {readonly value: Filter; readonly label: string}[] = [
    {value: "unfinished", label: "Unfinished"},
    {value: "paused", label: "Paused"},
    {value: "completed", label: "Completed"},
    {value: "failed", label: "Failed"},
    {value: "cancelled", label: "Cancelled"},
];

const STATES: Readonly<Record<Filter, readonly Schema<"TransferState">[]>> = {
    unfinished: [],
    paused: ["paused"],
    completed: ["succeeded"],
    failed: ["failed", "expired"],
    cancelled: ["cancelled"],
};

const MOVING_PERIOD = 2000;

const RESTING_PERIOD = 15_000;

export function TransfersPage(): ReactElement {
    const {id, holds} = useWorkspace();
    const [filter, setStateFilter] = useState<Filter>("unfinished");
    const [search, setSearch] = useState("");

    const query = useInfiniteQuery({
        ...transfersQuery(id, {state: STATES[filter]}),
        refetchInterval: ({state: {data: known}}) => known?.pages.some(page => page.items.some(isMoving)) === true
            ? MOVING_PERIOD
            : RESTING_PERIOD,
    });

    const {data, error, refetch} = query;
    const instances = useQuery({...instancesQuery(id), enabled: holds("instance.read")});
    const names = new Map((instances.data ?? []).map(instance => [instance.id, instance.name]));
    const items: readonly Transfer[] | undefined = data?.pages.flatMap(page => page.items);

    const needle: string = search.trim().toLowerCase();

    const shown: readonly Transfer[] = (items ?? []).filter(transfer => [
        nameTransfer(transfer),
        names.get(transfer.source.instanceId ?? "") ?? "",
        names.get(transfer.target.instanceId ?? "") ?? "",
        transfer.author.name,
    ].some(text => text.toLowerCase().includes(needle)));

    const columns: readonly Column<Transfer>[] = [
        {
            key: "file",
            label: "File",
            sort: nameTransfer,
            render: transfer => (
                <>
                    <span className="block max-w-72 truncate font-medium" title={nameTransfer(transfer)}>
                        {nameTransfer(transfer)}
                    </span>
                    {transfer.digest !== undefined && (
                        <span className="block"><Digest value={transfer.digest} /></span>
                    )}
                </>
            ),
        },
        {
            key: "route",
            label: "From and to",
            render: ({source, target}) => (
                <>
                    <TransferPlace end={source} names={names} />
                    <span className="block">
                        <span className="text-ink-mute">to </span>
                        <TransferPlace end={target} names={names} />
                    </span>
                </>
            ),
        },
        {key: "state", label: "State", render: transfer => <TransferStatus transfer={transfer} />},
        {key: "progress", label: "Progress", render: transfer => <TransferProgress transfer={transfer} />},
        {
            key: "started",
            label: "Started",
            above: "xl",
            sort: transfer => transfer.createdAt,
            render: transfer => (
                <span className="whitespace-nowrap" title={`Started by ${transfer.author.name}`}>
                    <Moment at={transfer.createdAt} />
                </span>
            ),
        },
        {key: "controls", label: "", render: transfer => <TransferControls transfer={transfer} />},
    ];

    return (
        <Page
            title="Transfers"
            summary="Finished transfers stay listed for 30 days."
        >
            <Toolbar label="Find transfers">
                <SearchField
                    label="Search transfers"
                    placeholder="File, instance, or person"
                    value={search}
                    onChange={setSearch}
                />
                <Select
                    aria-label="State"
                    value={filter}
                    className="max-w-48"
                    onChange={event => setStateFilter(event.target.value as Filter)}
                >
                    {FILTERS.map(({value, label}) => <option key={value} value={value}>{label}</option>)}
                </Select>
            </Toolbar>
            {error !== null && items === undefined && <Failure error={error} subject="transfers" retry={refetch} />}
            {items === undefined && error === null && <Pending />}
            {items?.length === 0 && (
                <Empty title={filter === "unfinished" ? "Nothing is being transferred" : "No transfers in this state"}>
                    Uploads and downloads of an instance's files, and uploads of assets, appear here.
                </Empty>
            )}
            {items !== undefined && items.length > 0 && shown.length === 0 && (
                <Empty
                    title="No transfers match"
                    action={<Button onClick={() => setSearch("")}>Clear filters</Button>}
                />
            )}
            {shown.length > 0 && (
                <DataTable
                    label="Transfers"
                    rows={shown}
                    columns={columns}
                    identify={transfer => transfer.id}
                    describe={nameTransfer}
                    order="-started"
                />
            )}
            <More query={query} />
        </Page>
    );
}

interface PlaceProps {
    readonly end: End;
    readonly names: ReadonlyMap<string, string>;
}

function TransferPlace({end, names}: PlaceProps): ReactElement {
    const {slug} = useWorkspace();
    const {kind, instanceId, volume} = end;

    if (kind === "client") {
        return <>Browser or CLI</>;
    }

    if (instanceId === undefined) {
        return <>Asset storage</>;
    }

    const name: string | undefined = names.get(instanceId);

    return (
        <>
            {name === undefined
                ? <span className="text-ink-mute">An instance not visible to you</span>
                : (
                    <Link
                        to="/$workspace/instances/$instanceId/$view"
                        params={{workspace: slug, instanceId, view: "files"}}
                        search={previous => ({
                            ...(previous.env === undefined ? {} : {env: previous.env}),
                            ...(volume === undefined ? {} : {volume}),
                        })}
                        title={name}
                        className="break-words underline decoration-edge underline-offset-3 hover:decoration-ink"
                    >
                        {name}
                    </Link>
                )}
            {volume !== undefined && <span className="block text-note text-ink-mute">Volume {volume}</span>}
        </>
    );
}
