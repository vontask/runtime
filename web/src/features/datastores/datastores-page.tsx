import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Input, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Divider, Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";

import {DetailDialog} from "./datastore-detail";
import {CreateDialog, DeleteDialog} from "./datastore-dialogs";
import {datastoresQuery, type Datastore} from "./datastore-queries";

type Intent =
    | {readonly kind: "create"}
    | {readonly kind: "open"; readonly datastore: Datastore}
    | {readonly kind: "delete"; readonly datastore: Datastore};

function describeEndpoint({host, port, database}: Datastore["endpoint"]): string {
    const address: string = `${host ?? ""}${port === undefined ? "" : `:${port}`}`;

    return database === undefined ? address : `${address}/${database}`;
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
            .some(text => text.toLowerCase().includes(needle)))
        .toSorted((left, right) => left.name.localeCompare(right.name));

    const create: ReactElement | false = writable && (
        <Button tone="primary" icon="add" onClick={() => setIntent({kind: "create"})}>Add database</Button>
    );

    return (
        <Page title="Databases" actions={items.length > 0 && create}>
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
                    <div className="mb-3 flex flex-wrap items-center gap-3">
                        <Input
                            type="search"
                            aria-label="Search databases"
                            placeholder="Search by name or address"
                            value={search}
                            className="max-w-72"
                            onChange={event => setSearch(event.target.value)}
                        />
                        <Select
                            aria-label="Engine"
                            value={engine}
                            className="max-w-48"
                            onChange={event => setEngine(event.target.value)}
                        >
                            <option value="">Every engine</option>
                            {engines.map(name => <option key={name} value={name}>{name}</option>)}
                        </Select>
                    </div>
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
                            <Ledger
                                label="Databases"
                                columns={["Name", "Engine", "Address", "Lives in", "Added", ""]}
                            >
                                {shown.map(datastore => (
                                    <tr key={datastore.id}>
                                        <Cell>
                                            <button
                                                type="button"
                                                onClick={() => setIntent({kind: "open", datastore})}
                                                className="font-medium break-all decoration-edge underline-offset-3 hover:underline"
                                            >
                                                {datastore.name}
                                            </button>
                                        </Cell>
                                        <Cell label="Engine">
                                            {datastore.engine}
                                            {datastore.driver !== "external" && (
                                                <span className="ml-2 text-note text-ink-mute">{datastore.driver}</span>
                                            )}
                                        </Cell>
                                        <Cell label="Address">
                                            <span className="font-mono text-code break-all">
                                                {describeEndpoint(datastore.endpoint)}
                                            </span>
                                        </Cell>
                                        <Cell label="Lives in">{datastore.ownerName}</Cell>
                                        <Cell label="Added"><Moment at={datastore.createdAt} /></Cell>
                                        <Cell>
                                            <Menu trigger={(
                                                <Button
                                                    small
                                                    tone="quiet"
                                                    icon="more"
                                                    aria-label={`Actions for ${datastore.name}`}
                                                />
                                            )}>
                                                <Item
                                                    icon="right"
                                                    onSelect={() => setIntent({kind: "open", datastore})}
                                                >
                                                    Open
                                                </Item>
                                                {can("datastore.destroy", {scopeId: datastore.scopeId}) && (
                                                    <>
                                                        <Divider />
                                                        <Item
                                                            icon="remove"
                                                            danger
                                                            onSelect={() => setIntent({kind: "delete", datastore})}
                                                        >
                                                            Delete database
                                                        </Item>
                                                    </>
                                                )}
                                            </Menu>
                                        </Cell>
                                    </tr>
                                ))}
                            </Ledger>
                        )}
                </>
            )}
            {intent?.kind === "create" && <CreateDialog onClose={() => setIntent(undefined)} />}
            {intent?.kind === "delete" && (
                <DeleteDialog datastore={intent.datastore} onClose={() => setIntent(undefined)} />
            )}
            {intent?.kind === "open" && (
                <DetailDialog datastore={intent.datastore} onClose={() => setIntent(undefined)} />
            )}
        </Page>
    );
}
