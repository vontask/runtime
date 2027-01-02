import type {ReactElement, ReactNode} from "react";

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
    /** Keeps what is written here while another file is open. */
    readonly owner: string;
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
        <div className="flex shrink-0 flex-wrap items-center gap-2 border-t border-rule bg-ground px-3 py-2">
            <Button tone="primary" busy={body.busy} disabled={blocked || body.blocked} onClick={onSave}>
                Save to draft
            </Button>
            <Button tone="quiet" onClick={body.onClose}>Cancel</Button>
            <p className="min-w-0 text-note text-ink-mute">
                {body.blocked && "Choose who it reaches first."}
                {!body.blocked && blocked && reason}
                {!body.blocked && !blocked && "Instances change only after you publish the draft and deploy."}
            </p>
        </div>
    );
}

interface AreaProps {
    readonly bar: ReactElement;
    /** The content takes the height itself, as the code editor does. */
    readonly fill?: boolean;
    readonly children: ReactNode;
}

/** The form of one entry above the bar that saves it, which stays in reach while the form scrolls. */
export function EditorArea({bar, fill = false, children}: AreaProps): ReactElement {
    return (
        <>
            <div
                className={fill ? "flex min-h-0 flex-1 flex-col" : "relative min-h-0 flex-1 overflow-y-auto px-4 py-3"}
            >
                {children}
            </div>
            {bar}
        </>
    );
}
