import {Link} from "@tanstack/react-router";
import {useMemo, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {useWorkspace} from "@/app/workspace";
import {useWithdrawal} from "@/features/drafts/working-draft";
import {pickIcon} from "@/features/files/file-icon";
import type {FileNode} from "@/features/files/file-nodes";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Icon, type IconName} from "@/ui/icon";
import {SelectionBar} from "@/ui/toolbar";

import {writeFolder, writeItem, type AddressStyle} from "./item-address";
import {nameState} from "./item-badges";
import {assessItem, describeOrigin, nameDecider, type DeployedFiles, type ItemState} from "./item-state";
import type {Item} from "./items";
import {formatBytes, type Held, type Layer} from "./layers";

/** The shape of an item, with the same symbol wherever it is listed. */
export function pickShape({name, kind, value}: FileNode<Item>, state: ItemState | undefined, open = false): IconName {
    if (state?.standing === "excluded") {
        return "exclusion";
    }

    switch (value?.kind) {
        case "workload":
            return "workload";
        case "variable":
            return value.variable?.source.secret === undefined ? "variable" : "secret";
        default:
            return pickIcon(name, kind, open);
    }
}

interface ListProps {
    readonly nodes: readonly FileNode<Item>[];
    /** Shows paths instead of names, because the entries come from several folders. */
    readonly found: boolean;
    readonly scopeId: string;
    readonly layers: readonly Layer[];
    readonly files: DeployedFiles | undefined;
    readonly style: AddressStyle;
    readonly unsaved: (item: Item) => boolean;
    readonly editable: boolean;
    readonly menu: (node: FileNode<Item>) => ReactNode;
}

/** One folder of the configuration with what each entry holds, where it is set, and what can be done to several. */
export function ItemList(props: ListProps): ReactElement {
    const {nodes, found, scopeId, layers, files, style, unsaved, editable, menu} = props;
    const {name: root} = useWorkspace();
    const withdrawal = useWithdrawal();
    const [selected, setSelectedPaths] = useState<ReadonlySet<string>>(new Set());

    // An entry that is hidden or gone does not count, so nothing out of sight is ever changed.
    const held: readonly Held[] = nodes
        .filter(({path}) => selected.has(path))
        .flatMap(({value}) => value?.held ?? []);

    const count: number = nodes.filter(({path}) => selected.has(path)).length;
    const drafted: readonly Held[] = held.filter(({change}) => change !== undefined);
    const removable: readonly Held[] = held.filter(({entry, change}) => entry !== undefined && change?.delete !== true);

    const columns: readonly Column<FileNode<Item>>[] = useMemo(() => {
        function assess({value}: FileNode<Item>): ItemState | undefined {
            return value === undefined ? undefined : assessItem(value, scopeId, files);
        }

        return [
            {
                key: "name",
                label: "Name",
                // Folders and what is not a file stay together at one end, in either direction.
                sort: node => `${node.kind === "folder" ? 0 : 1} ${found ? node.path : node.name}`,
                render: node => {
                    const {path, name, kind, value} = node;
                    const state: ItemState | undefined = assess(node);

                    return (
                        <Link
                            to="."
                            search={previous => ({
                                ...previous,
                                ...(value === undefined ? writeFolder(path) : writeItem(value.key, style)),
                            })}
                            data-entry={path}
                            data-resource=""
                            className="flex min-w-0 items-center gap-2 decoration-edge underline-offset-3 hover:underline"
                        >
                            <Icon name={pickShape(node, state)} className="text-ink-mute" />
                            <span
                                className={`min-w-0 break-all ${kind === "folder" ? "font-medium" : ""} ${state?.standing === "excluded" ? "text-ink-mute line-through" : ""}`}
                            >
                                {found && value?.kind === "file" ? path : name}
                            </span>
                        </Link>
                    );
                },
            },
            {
                key: "state",
                label: "State",
                sort: node => {
                    const state: ItemState | undefined = assess(node);

                    return state === undefined ? undefined : nameState(state);
                },
                render: node => {
                    const state: ItemState | undefined = assess(node);

                    if (state === undefined || node.value === undefined) {
                        return null;
                    }

                    return (
                        <span className="flex flex-wrap items-center gap-x-2">
                            <span className={state.draft === undefined ? "text-ink-soft" : "text-here"}>
                                {nameState(state)}
                            </span>
                            {unsaved(node.value) && <span className="text-note text-warn">Unsaved</span>}
                            {state.deployed === false && (
                                <span className="text-note text-ink-mute">Not deployed yet</span>
                            )}
                            {state.mandatory && (
                                <span title="Mandatory, so it can’t be overridden">
                                    <Icon name="lock" size={12} className="text-ink-mute" />
                                </span>
                            )}
                        </span>
                    );
                },
            },
            {
                key: "origin",
                label: "Comes from",
                above: "lg",
                sort: ({value}) => value === undefined ? undefined : nameDecider(value.provenance, layers, root),
                render: ({value}) => value !== undefined && (
                    <span className="text-ink-soft" title={describeOrigin(value.provenance, layers, root)}>
                        {nameDecider(value.provenance, layers, root)}
                    </span>
                ),
            },
            ...(nodes.every(({value}) => value?.file === undefined) ? [] : [{
                key: "size",
                label: "Size",
                numeric: true,
                above: "md",
                sort: ({value}) => value?.file?.size,
                render: ({value}) => value?.file !== undefined && (
                    <span className="whitespace-nowrap text-ink-soft">{formatBytes(value.file.size)}</span>
                ),
            } satisfies Column<FileNode<Item>>]),
        ];
    }, [nodes, scopeId, files, layers, root, style, found, unsaved]);

    return (
        <>
            {editable && (
                <SelectionBar count={count} noun="entry" plural="entries" onClear={() => setSelectedPaths(new Set())}>
                    <Button
                        small
                        icon="revert"
                        busy={withdrawal.isPending}
                        disabled={drafted.length === 0}
                        onClick={() => withdrawal.mutate({items: drafted, depth: "draft"})}
                    >
                        Drop drafted changes
                    </Button>
                    <Button
                        small
                        icon="remove"
                        busy={withdrawal.isPending}
                        disabled={removable.length === 0}
                        onClick={() => withdrawal.mutate({items: removable, depth: "entry"})}
                    >
                        Remove what is set here
                    </Button>
                    {removable.length === 0 && drafted.length === 0 && (
                        <span className="text-note text-ink-soft">All of these are inherited, so nothing is set here.</span>
                    )}
                </SelectionBar>
            )}
            <DataTable
                label="Configuration"
                rows={nodes}
                columns={columns}
                identify={({path}) => path}
                describe={({name}) => name}
                memory="configuration"
                menu={menu}
                {...(editable ? {selected, onSelect: setSelectedPaths} : {})}
            />
        </>
    );
}
