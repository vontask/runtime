import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {ListDetail} from "@/ui/detail-pane";
import {Select} from "@/ui/field";
import {Divider, Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {DatastoreDetail} from "./datastore-detail";
import {CreateDialog, DeleteDialog} from "./datastore-dialogs";
import {datastoresQuery, type Datastore} from "./datastore-queries";
import {nameEngine} from "./engine-name";

type Intent =
    | {readonly kind: "create"}
    | {readonly kind: "open"; readonly datastore: Datastore}
    | {readonly kind: "delete"; readonly datastore: Datastore};

function describeEndpoint({host, port, database}: Datastore["endpoint"]): string {
    const address: string = `${host ?? ""}${port === undefined ? "" : `:${port}`}`;

    return database === undefined ? address : `${address}/${database}`;
}

function describeColumns(onOpen: (datastore: Datastore) => void): readonly Column<Datastore>[] {
    return [
        {
            key: "name",
            label: "Name",
            sort: datastore => datastore.name,
            render: datastore => (
                <button
                    type="button"
                    onClick={() => onOpen(datastore)}
                    className="text-left font-medium break-words decoration-edge underline-offset-3 hover:underline"
                >
                    {datastore.name}
                </button>
            ),
        },
        {
            key: "engine",
            label: "Engine",
            sort: datastore => datastore.engine,
            render: datastore => (
                <>
                    {nameEngine(datastore.engine)}
                    {datastore.driver !== "external" && (
                        <span className="ml-2 text-note text-ink-mute">{datastore.driver}</span>
                    )}
                </>
            ),
        },
        {
            key: "address",
            label: "Address",
            above: "lg",
            render: datastore => (
                <span className="font-mono text-code break-all">{describeEndpoint(datastore.endpoint)}</span>
            ),
        },
        {key: "owner", label: "Owner", sort: datastore => datastore.ownerName, render: ({ownerName}) => ownerName},
        {
            key: "added",
            label: "Added",
            above: "xl",
            sort: datastore => datastore.createdAt,
            render: datastore => <Moment at={datastore.createdAt} />,
        },
    ];
}

export function DatastoresPage(): ReactElement {
    const {id, can} = useWorkspace();
    const {data, error, refetch} = useQuery(datastoresQuery(id));
    const [intent, setIntent] = useState<Intent>();
    const [search, setSearch] = useState("");
    const [engine, setEngine] = useState("");
    const writable: boolean = can("datastore.create");
    const items: readonly Datastore[] = data ?? [];
    const engines: readonly string[] = [...new Set(items.map(item => item.engine))].sort();
    const needle: string = search.trim().toLowerCase();

    const shown: readonly Datastore[] = items
        .filter(item => engine === "" || item.engine === engine)
        .filter(item => [item.name, item.ownerName, describeEndpoint(item.endpoint)]
            .some(text => text.toLowerCase().includes(needle)));

    function drawMenu(datastore: Datastore): ReactElement {
        return (
            <>
                <Item icon="right" onSelect={() => setIntent({kind: "open", datastore})}>Open</Item>
                {can("datastore.destroy", {scopeId: datastore.scopeId}) && (
                    <>
                        <Divider />
                        <Item icon="remove" danger onSelect={() => setIntent({kind: "delete", datastore})}>
                            Delete database
                        </Item>
                    </>
                )}
            </>
        );
    }

    const create: ReactElement | false = writable && (
        <Button tone="primary" icon="add" onClick={() => setIntent({kind: "create"})}>Add database</Button>
    );

    return (
        <Page fill title="Databases" actions={items.length > 0 && create}>
            <ListDetail
                name="datastores"
                label="Database details"
                detail={intent?.kind === "open"
                    ? (
                        <DatastoreDetail
                            key={intent.datastore.id}
                            datastore={intent.datastore}
                            onClose={() => setIntent(undefined)}
                        />
                    )
                    : undefined}
                onClose={() => setIntent(undefined)}
            >
                {error !== null && <Failure error={error} subject="databases" retry={refetch} />}
                {data === undefined && error === null && <Pending />}
                {data !== undefined && items.length === 0 && (
                    <Empty title="No databases" action={create}>
                        Add a database or cache that already exists, so applications can be given its address and
                        credentials. Runtime doesn&apos;t have to host it.
                    </Empty>
                )}
                {items.length > 0 && (
                    <>
                        <Toolbar label="Find databases">
                            <SearchField
                                label="Search databases"
                                placeholder="Name, owner, or address"
                                value={search}
                                onChange={setSearch}
                            />
                            <Select
                                aria-label="Engine"
                                value={engine}
                                className="max-w-48"
                                onChange={event => setEngine(event.target.value)}
                            >
                                <option value="">Every engine</option>
                                {engines.map(name => <option key={name} value={name}>{nameEngine(name)}</option>)}
                            </Select>
                        </Toolbar>
                        {shown.length === 0
                            ? (
                                <Empty
                                    title="No databases match"
                                    action={(
                                        <Button
                                            onClick={() => {
                                                setSearch("");
                                                setEngine("");
                                            }}
                                        >
                                            Clear filters
                                        </Button>
                                    )}
                                />
                            )
                            : (
                                <DataTable
                                    label="Databases"
                                    rows={shown}
                                    columns={describeColumns(datastore => setIntent({kind: "open", datastore}))}
                                    identify={datastore => datastore.id}
                                    describe={datastore => datastore.name}
                                    order="name"
                                    menu={drawMenu}
                                />
                            )}
                    </>
                )}
            </ListDetail>
            {intent?.kind === "create" && <CreateDialog onClose={() => setIntent(undefined)} />}
            {intent?.kind === "delete" && (
                <DeleteDialog datastore={intent.datastore} onClose={() => setIntent(undefined)} />
            )}
        </Page>
    );
}
