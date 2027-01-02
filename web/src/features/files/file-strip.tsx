import {useId, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {Button} from "@/ui/button";

interface StripProps {
    /** Names the region, such as "Uploads". */
    readonly label: string;
    /** Says in one line what the list holds, which is all that shows while it is closed. */
    readonly summary: string;
    /** Opens the list until the reader decides otherwise, because something in it needs an answer. */
    readonly urgent?: boolean;
    readonly actions?: ReactNode;
    readonly children: ReactNode;
}

/** Work that goes on beside the files. It takes one line above them, and its list only opens when it is needed. */
export function FileStrip({label, summary, urgent = false, actions, children}: StripProps): ReactElement {
    const id: string = useId();
    const [chosen, setOpenChoice] = useState<boolean>();
    const open: boolean = chosen ?? urgent;

    return (
        <section aria-label={label} className="mb-2 rounded-sm bg-sunk px-2 py-1">
            <div className="flex min-h-7 flex-wrap items-center gap-x-2">
                <Button
                    small
                    tone="quiet"
                    icon={open ? "down" : "right"}
                    aria-label={`${open ? "Hide" : "Show"} ${label.toLowerCase()}`}
                    aria-expanded={open}
                    aria-controls={open ? id : undefined}
                    onClick={() => setOpenChoice(!open)}
                />
                <p role="status" className="min-w-0 flex-1 font-medium">{summary}</p>
                {actions}
            </div>
            {open && <div id={id} className="max-h-60 overflow-y-auto px-1">{children}</div>}
        </section>
    );
}
