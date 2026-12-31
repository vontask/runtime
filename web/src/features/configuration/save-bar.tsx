import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {Button} from "@/ui/button";

import type {Item} from "./items";
import type {Held} from "./layers";

export type Payload = Partial<Pick<Schema<"ChangePut">, "file" | "asset" | "patch" | "variable" | "workload">>;

/** What every editor of one kind of entry receives. */
export interface EditorBody {
    readonly node: ScopeNode;
    readonly item: Item;
    /** The entry of this kind already held for the chosen environment. */
    readonly held: Held | undefined;
    readonly environmentId: string | undefined;
    readonly effective: Schema<"Effective"> | undefined;
    readonly busy: boolean;
    readonly blocked: boolean;
    readonly onSave: (payload: Payload) => void;
    readonly onClose: () => void;
}

interface SaveProps {
    readonly body: EditorBody;
    readonly blocked?: boolean;
    /** Why saving is blocked, where the form does not make it obvious. */
    readonly reason?: string | undefined;
    readonly onSave: () => void;
}

export function SaveBar({body, blocked = false, reason, onSave}: SaveProps): ReactElement {
    return (
        <div className="sticky bottom-0 z-10 -mx-1 mt-4 flex items-center gap-2 bg-sheet px-1 py-3">
            <Button tone="primary" busy={body.busy} disabled={blocked || body.blocked} onClick={onSave}>
                Add to draft
            </Button>
            <Button tone="quiet" onClick={body.onClose}>Cancel</Button>
            {body.blocked && <p className="text-ink-mute">Choose who it reaches first.</p>}
            {!body.blocked && blocked && reason !== undefined && <p className="text-ink-mute">{reason}</p>}
        </div>
    );
}
