import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {useRemoval, useUndo} from "@/features/drafts/working-draft";
import {choosePermission, readTarget, type Conversion, type ConversionTarget} from "@/features/secrets/conversion-access";
import {ConversionDialog} from "@/features/secrets/conversion-dialog";
import {Item as MenuItem} from "@/ui/menu";

import type {Item} from "./items";
import {detectFormat, type EntryKind, type Held} from "./layers";

/** What the entries of a menu do. They outlive the menu, which closes before a dialog opens. */
export interface EntryActions {
    readonly remove: (held: Held) => void;
    readonly undo: (held: Held) => void;
    readonly convert: (conversion: Conversion) => void;
    readonly dialog: ReactElement | undefined;
}

export function useEntryActions(): EntryActions {
    const removal = useRemoval();
    const undo = useUndo();
    const [conversion, setCurrentConversion] = useState<Conversion>();

    return {
        remove: held => removal.mutate(held),
        undo: held => held.change !== undefined && undo.mutate(held.change),
        convert: setCurrentConversion,
        dialog: conversion === undefined
            ? undefined
            : <ConversionDialog {...conversion} onClose={() => setCurrentConversion(undefined)} />,
    };
}

/** Changing kind drafts a deletion beside the new entry. The new entry is the one worth showing. */
export function findHeld({held}: Item, environmentId: string | undefined): Held | undefined {
    const rivals: readonly Held[] = held.filter(entry => entry.environmentId === environmentId);

    return rivals.find(entry => entry.change?.delete !== true) ?? rivals[0];
}

interface ItemsProps {
    readonly item: Item;
    /** What the place that would change already holds. */
    readonly held: Held | undefined;
    readonly actions: EntryActions;
    readonly onEdit: (kind: EntryKind) => void;
}

/** Everything that can be done to one item in one place, for a menu of any kind. */
export function EntryItems({item, held, actions, onEdit}: ItemsProps): ReactElement {
    const {can} = useWorkspace();
    const {kind, path, file} = item;
    const change = held?.change;
    const removed: boolean = change?.delete === true;
    const entry: Schema<"Entry"> | undefined = change === undefined ? held?.entry : undefined;
    const target: ConversionTarget | undefined = entry === undefined ? undefined : readTarget(entry);
    const patchable: boolean = kind === "file" && file?.asset !== true && detectFormat(path) !== undefined;

    return (
        <>
            {held !== undefined && !removed && held.kind !== "exclusion" && (
                <MenuItem icon="draft" onSelect={() => onEdit(held.kind)}>Edit</MenuItem>
            )}
            {held === undefined && kind !== "file" && (
                <MenuItem icon="draft" onSelect={() => onEdit(kind)}>Set here</MenuItem>
            )}
            {patchable && held?.kind !== "patch" && (
                <MenuItem icon="patch" note="Everything else is still inherited" onSelect={() => onEdit("patch")}>
                    Override some values
                </MenuItem>
            )}
            {kind === "file" && held?.kind !== "file" && (
                <MenuItem
                    icon="file"
                    note="Later changes to the inherited file have no effect here"
                    onSelect={() => onEdit("file")}
                >
                    Replace the file
                </MenuItem>
            )}
            {kind === "file" && held?.kind !== "asset" && (
                <MenuItem icon="asset" note="Use an uploaded file" onSelect={() => onEdit("asset")}>
                    Replace with an asset
                </MenuItem>
            )}
            {kind === "file" && held?.kind !== "exclusion" && (
                <MenuItem icon="exclusion" note="Deploy without this file" onSelect={() => onEdit("exclusion")}>
                    Leave it out
                </MenuItem>
            )}
            {entry !== undefined && target !== undefined && can(choosePermission(target), entry) && (
                <MenuItem
                    icon={target === "secret" ? "lock" : "reveal"}
                    note={target === "secret" ? "Encrypt the value" : "Make the value readable"}
                    onSelect={() => actions.convert({target, entries: [entry.id]})}
                >
                    {target === "secret" ? "Turn into a secret" : "Turn into plaintext"}
                </MenuItem>
            )}
            {held !== undefined && change !== undefined && (
                <MenuItem icon="revert" onSelect={() => actions.undo(held)}>Drop the drafted change</MenuItem>
            )}
            {held?.entry !== undefined && !removed && (
                <MenuItem icon="remove" danger onSelect={() => actions.remove(held)}>Remove what is set here</MenuItem>
            )}
        </>
    );
}
