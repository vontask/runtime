import type {ReactElement} from "react";

import {Icon} from "@/ui/icon";
import {Status} from "@/ui/status";

import type {ItemDraft, ItemStanding, ItemState} from "./item-state";

const DRAFTS: Readonly<Record<ItemDraft, string>> = {
    added: "New in your draft",
    changed: "Changed in your draft",
    removed: "Removal in your draft",
};

const STANDINGS: Readonly<Record<ItemStanding, string>> = {
    inherited: "Inherited",
    own: "Set here",
    override: "Overridden here",
    excluded: "Left out",
};

/** Names the one thing that matters most about an item. What only a draft does comes before what is published. */
export function nameState({standing, draft}: ItemState): string {
    if (draft !== undefined) {
        return DRAFTS[draft];
    }

    return standing === undefined ? "" : STANDINGS[standing];
}

/** What is not yet published, what is not yet running, and what cannot be changed here. */
export function ItemBadges({state}: {readonly state: ItemState}): ReactElement {
    const {draft, deployed, mandatory} = state;

    return (
        <>
            {draft !== undefined && <span className="font-medium text-here">{DRAFTS[draft]}</span>}
            {deployed === false && <Status tone="waiting">Published, but not deployed here yet</Status>}
            {mandatory && (
                <span className="flex items-center gap-1">
                    <Icon name="lock" size={12} />
                    Mandatory, so it can’t be overridden
                </span>
            )}
        </>
    );
}
