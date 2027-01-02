import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Menu} from "@/ui/menu";

import {EntryItems, findHeld, type EntryActions} from "./entry-actions";
import type {Item} from "./items";
import {createKey, nameLayer, type EntryKind, type Held, type Layer, type Provenance} from "./layers";

function describeRole(kind: EntryKind, first: boolean): string {
    switch (kind) {
        case "file":
            return first ? "Provides the file" : "Replaces the file";
        case "asset":
            return first ? "Provides the asset" : "Replaces it with an asset";
        case "patch":
            return "Overrides some values";
        case "exclusion":
            return "Leaves the file out";
        case "variable":
            return "Sets the value";
        case "workload":
            return first ? "Sets the container and resources" : "Changes the container or resources";
    }
}

interface LayerProps {
    readonly layer: Layer;
    readonly source: Provenance | undefined;
    readonly first: boolean;
    readonly viewed: boolean;
    readonly held: Held | undefined;
    readonly item: Item;
    readonly actions: EntryActions;
    readonly onView: () => void;
    readonly onEdit: (kind: EntryKind) => void;
}

function LayerRow(props: LayerProps): ReactElement {
    const {layer, source, first, viewed, held, item, actions, onView, onEdit} = props;
    const {name: root, can} = useWorkspace();
    const {node, environment, here} = layer;
    const editable: boolean = here && can("config.write", {scopeId: node.scope.id, environmentId: environment?.id});
    const change = held?.change;
    const removed: boolean = change?.delete === true;

    return (
        <li className={`flex min-h-8 flex-wrap items-center gap-x-3 rounded-sm pr-1 pl-2 ${viewed ? "bg-here-wash" : ""}`}>
            <span className={`min-w-0 flex-1 py-1 ${environment === undefined ? "" : "pl-4"}`}>
                {source === undefined
                    ? <span className="text-ink-mute">{nameLayer(layer, root)}</span>
                    : (
                        <button
                            type="button"
                            aria-pressed={viewed}
                            onClick={onView}
                            className="text-left decoration-edge underline-offset-3 hover:underline"
                        >
                            <span className="font-medium">{nameLayer(layer, root)}</span>
                            <span className="ml-2 text-ink-soft">{describeRole(source.kind, first)}</span>
                        </button>
                    )}
                {change !== undefined && (
                    <span className="ml-2 text-here">{removed ? "Removal in your draft" : "In your draft"}</span>
                )}
            </span>
            {source?.mandatory === true && (
                <span className="flex items-center gap-1 text-note text-ink-soft">
                    <Icon name="lock" size={14} />
                    Mandatory
                </span>
            )}
            {source?.revision !== undefined && change === undefined && (
                <span className="text-note text-ink-mute">Revision {source.revision}</span>
            )}
            {editable && (
                <span className="flex items-center">
                    {held !== undefined && !removed && held.kind !== "exclusion" && (
                        <Button small tone="quiet" onClick={() => onEdit(held.kind)}>Edit</Button>
                    )}
                    {held === undefined && item.kind !== "file" && (
                        <Button small tone="quiet" onClick={() => onEdit(item.kind)}>Set here</Button>
                    )}
                    {(held !== undefined || item.kind === "file") && (
                        <Menu
                            trigger={held === undefined
                                ? <Button small tone="quiet">Override</Button>
                                : (
                                    <Button
                                        small
                                        tone="quiet"
                                        icon="more"
                                        aria-label={`Actions for ${nameLayer(layer, root)}`}
                                    />
                                )}
                        >
                            <EntryItems item={item} held={held} actions={actions} onEdit={onEdit} />
                        </Menu>
                    )}
                </span>
            )}
        </li>
    );
}

interface ListProps {
    readonly item: Item;
    readonly layers: readonly Layer[];
    readonly viewed: string | undefined;
    readonly actions: EntryActions;
    readonly onView: (key: string | undefined) => void;
    readonly onEdit: (kind: EntryKind, layer: Layer) => void;
}

/** Every place that contributes to an item, from the one that decides to the most general one. */
export function LayerList({item, layers, viewed, actions, onView, onEdit}: ListProps): ReactElement {
    const {name: root} = useWorkspace();
    const {provenance} = item;
    const sources = new Map(provenance.map(source => [createKey(source.scopeId, source.environmentId), source]));
    const relevant: readonly Layer[] = layers.filter(({here, key}) => here || sources.has(key));
    const silent: readonly Layer[] = layers.filter(layer => !relevant.includes(layer));

    return (
        <section aria-label="Layers" className="max-h-[40dvh] shrink-0 overflow-y-auto border-b border-rule px-2 py-1">
            <ol>
                {relevant.toReversed().map(layer => {
                    const {key, here, environment} = layer;
                    const source: Provenance | undefined = sources.get(key);

                    return (
                        <LayerRow
                            key={key}
                            layer={layer}
                            source={source}
                            first={source === provenance[0]}
                            viewed={key === viewed}
                            held={here ? findHeld(item, environment?.id) : undefined}
                            item={item}
                            actions={actions}
                            onView={() => onView(viewed === key ? undefined : key)}
                            onEdit={kind => onEdit(kind, layer)}
                        />
                    );
                })}
            </ol>
            {silent.length > 0 && (
                <p className="px-2 py-1 text-note text-ink-mute">
                    Not set in {silent.toReversed().map(layer => nameLayer(layer, root)).join(", ")}
                </p>
            )}
        </section>
    );
}
