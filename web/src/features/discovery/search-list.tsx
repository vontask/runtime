import {useInfiniteQuery, useMutation, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {inventoriesQuery, type LoopPlace} from "@/api/queries";
import {refreshResources} from "@/api/refresh";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {useAddress} from "@/features/loop/address";
import {ScopeSelect} from "@/features/loop/list-filter";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Dialog, Form} from "@/ui/dialog";
import {More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";
import {SelectionBar} from "@/ui/toolbar";

import {LIMITS} from "./file-text";

type Inventory = Schema<"DiscoveryInventory">;

/** The most instances that the server accepts in one request. */
const INSTANCE_LIMIT = 200;

const FOLDERS_SHOWN = 3;

interface ListProps {
    readonly place: LoopPlace;
    readonly general?: boolean;
    /** Leaves out what the page is already about. */
    readonly single?: boolean;
}

/** When every instance was last searched, what the search left out, and which folders hold the most. */
export function SearchList({place, general = false, single = false}: ListProps): ReactElement {
    const {id, slug, can} = useWorkspace();
    const [{scope}, updateAddress] = useAddress();
    const [marked, setMarkedIds] = useState<ReadonlySet<string>>(new Set());
    const client = useQueryClient();
    const announce = useToast();
    const query = useInfiniteQuery(inventoriesQuery(id, place));
    const inventories: readonly Inventory[] = query.data?.pages.flatMap(page => page.items) ?? [];

    const choices: readonly Inventory[] = inventories.filter(({applicationId, environmentId, instanceId}) =>
        can("file.read", {scopeId: applicationId, environmentId, instanceId}));

    const chosen: readonly Inventory[] = choices.filter(({instanceId}) => marked.has(instanceId));

    const mutation = useMutation({
        mutationFn: (instanceIds: readonly string[]) =>
            unwrap(api.POST("/workspaces/{workspaceId}/discovery/searches", {
                params: {path: {workspaceId: id}},
                body: {instanceIds: [...instanceIds]},
            })),
        onSuccess: ({items}) => {
            const accepted: number = items.filter(item => item.accepted).length;

            if (accepted > 0) {
                announce(`Search requested on ${countNoun(accepted, "instance")}`);
            }

            setMarkedIds(new Set());
        },
        onError: failure => announce(failure.message, true),
        onSettled: () => refreshResources(client, id, resource => resource === "discovery" || resource === "audit"),
    });

    const refused = mutation.data?.items.filter(item => !item.accepted) ?? [];
    const names = new Map(inventories.map(({instanceId, instanceName}) => [instanceId, instanceName]));

    const columns: readonly Column<Inventory>[] = [
        ...(single ? [] : [{
            key: "instance",
            label: "Instance",
            render: ({instanceId, instanceName, applicationId, environmentId}: Inventory) => (
                <>
                    <Link
                        data-resource
                        to="/$workspace/instances/$instanceId"
                        params={{workspace: slug, instanceId}}
                        className="inline-flex min-h-6 items-center font-medium decoration-edge underline-offset-3
                            hover:underline"
                    >
                        {instanceName}
                    </Link>
                    <span className="block text-note leading-6 text-ink-mute">
                        <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                    </span>
                </>
            ),
        }]),
        {key: "latest", label: "Latest search", render: inventory => <LatestSearch inventory={inventory} />},
        {
            key: "files",
            label: "Files",
            numeric: true,
            render: ({at, files}) => at === undefined
                ? <span className="text-ink-mute">Unknown</span>
                : files.toLocaleString("en-AU"),
        },
        {key: "folders", label: "Largest folders", render: inventory => <FolderList inventory={inventory} />},
        {
            key: "search",
            label: "",
            render: inventory => choices.includes(inventory) && (
                <Button
                    small
                    icon="search"
                    busy={mutation.isPending}
                    aria-label={`Search now on ${inventory.instanceName}`}
                    onClick={() => mutation.mutate([inventory.instanceId])}
                >
                    Search now
                </Button>
            ),
        },
    ];

    return (
        <>
            {general && (
                <div className="mb-3 w-full sm:w-60">
                    <ScopeSelect value={scope} onChange={value => updateAddress({scope: value})} />
                </div>
            )}
            <SelectionBar count={chosen.length} noun="instance" onClear={() => setMarkedIds(new Set())}>
                <Button
                    small
                    icon="search"
                    busy={mutation.isPending}
                    disabled={chosen.length > INSTANCE_LIMIT}
                    onClick={() => mutation.mutate(chosen.map(({instanceId}) => instanceId))}
                >
                    Search now
                </Button>
                {chosen.length > INSTANCE_LIMIT && (
                    <span className="text-warn">Choose at most {INSTANCE_LIMIT} instances at once.</span>
                )}
            </SelectionBar>
            {query.error !== null && <Failure error={query.error} subject="searches" retry={query.refetch} />}
            {query.isPending && <Pending rows={single ? 1 : 5} />}
            {query.isSuccess && inventories.length === 0 && (
                <p className="max-w-2xl py-2 text-ink-mute">
                    No instance here is searched for other files. Add search rules to a live change policy.
                </p>
            )}
            {inventories.length > 0 && (
                <DataTable
                    label="Searches"
                    rows={inventories}
                    columns={columns}
                    identify={({instanceId}) => instanceId}
                    describe={({instanceName}) => instanceName}
                    {...(!single && choices.length > 0 ? {selected: marked, onSelect: setMarkedIds} : {})}
                />
            )}
            <More query={query} label="Load more" />
            {refused.length > 0 && (
                <Dialog
                    open
                    title={`Search refused on ${countNoun(refused.length, "instance")}`}
                    onClose={mutation.reset}
                >
                    <Form action="Done" busy={false} error={null} onSubmit={mutation.reset}>
                        <ul className="border-t border-rule">
                            {refused.map(({instanceId, code, message}) => (
                                <li key={instanceId} className="border-b border-rule py-2">
                                    <span className="font-medium">{names.get(instanceId) ?? "An instance"}</span>
                                    <span className="block text-ink-soft">{message ?? code}</span>
                                </li>
                            ))}
                        </ul>
                    </Form>
                </Dialog>
            )}
        </>
    );
}

interface InventoryProps {
    readonly inventory: Inventory;
}

function LatestSearch({inventory: {at, limit, requestedAt}}: InventoryProps): ReactElement {
    return (
        <>
            {at === undefined ? <span className="text-ink-mute">Not yet searched</span> : <Moment at={at} />}
            {requestedAt !== undefined && (
                <span className="block"><Status tone="moving">Requested <Moment at={requestedAt} /></Status></span>
            )}
            {limit !== undefined && (
                <span className="block max-w-xs text-note text-ink-soft">
                    <Status tone="warning">Incomplete</Status>
                    <span className="block">{LIMITS[limit]}</span>
                </span>
            )}
        </>
    );
}

/** Bars compare folders of one instance only, because the largest folder of another says nothing about it. */
function FolderList({inventory: {folders}}: InventoryProps): ReactElement {
    const [expanded, setListExpanded] = useState(false);
    const shown = expanded ? folders : folders.slice(0, FOLDERS_SHOWN);
    const largest: number = Math.max(1, ...folders.map(folder => folder.bytes));

    if (folders.length === 0) {
        return <span className="text-ink-mute">None</span>;
    }

    return (
        <ul className="w-full max-w-sm">
            {shown.map(({path, files, bytes}) => (
                <li key={path} className="mb-1.5">
                    <span className="flex justify-between gap-4 text-note">
                        <span className="break-all">{path === "" ? "/" : path}</span>
                        <span className="shrink-0 text-ink-mute">
                            {formatBytes(bytes)} in {countNoun(files, "file")}
                        </span>
                    </span>
                    <span aria-hidden className="mt-0.5 block h-0.5 bg-rule">
                        <span className="block h-full bg-ink-mute" style={{width: `${(bytes / largest) * 100}%`}} />
                    </span>
                </li>
            ))}
            {folders.length > FOLDERS_SHOWN && (
                <li>
                    <button
                        type="button"
                        aria-expanded={expanded}
                        onClick={() => setListExpanded(!expanded)}
                        className="min-h-6 text-note underline decoration-edge underline-offset-3 hover:text-ink"
                    >
                        {expanded ? "Show fewer" : `Show all ${folders.length}`}
                    </button>
                </li>
            )}
        </ul>
    );
}
