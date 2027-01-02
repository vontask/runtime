import {useSyncExternalStore} from "react";
import type {KeyboardEvent, ReactElement, ReactNode} from "react";

import {Button} from "./button";
import {SplitPane, usePanel, type PanelState} from "./split-pane";

/** The width from which `SplitPane` shows its panel beside the content. */
const WIDE = "(min-width: 48rem)";

function watchWidth(changed: () => void): () => void {
    const media: MediaQueryList | undefined = typeof matchMedia === "function" ? matchMedia(WIDE) : undefined;

    media?.addEventListener("change", changed);

    return () => media?.removeEventListener("change", changed);
}

/** Whether the window has room for a panel beside a list. */
export function useWideWindow(): boolean {
    return useSyncExternalStore(watchWidth, () => typeof matchMedia !== "function" || matchMedia(WIDE).matches);
}

interface ListProps {
    /** Names the panel, so that each list remembers its own width. */
    readonly name: string;
    readonly label: string;
    /** The details of the chosen row. Nothing is shown beside the list without it. */
    readonly detail: ReactElement | undefined;
    readonly onClose: () => void;
    readonly children: ReactNode;
}

/** A list with the details of one row beside it, or over the page in a narrow window. */
export function ListDetail({name, label, detail, onClose, children}: ListProps): ReactElement {
    const stored: PanelState = usePanel(name, {initial: 448, minimum: 320, maximum: 720});
    const wide: boolean = useWideWindow();
    const chosen: boolean = detail !== undefined;

    const panel: PanelState = {
        ...stored,
        open: chosen && wide,
        drawn: chosen && !wide,
        setDrawn: drawn => {
            if (!drawn) {
                onClose();
            }
        },
    };

    return (
        <SplitPane side="right" label={label} panel={panel} pane={detail}>
            <div className={`min-h-0 flex-1 overflow-auto ${chosen ? "md:pr-4" : ""}`}>{children}</div>
        </SplitPane>
    );
}

interface DetailProps {
    readonly title: string;
    readonly summary?: ReactNode;
    readonly footer?: ReactNode;
    readonly onClose: () => void;
    readonly children: ReactNode;
}

export function DetailPane({title, summary, footer, onClose, children}: DetailProps): ReactElement {
    function press(event: KeyboardEvent): void {
        if (event.key === "Escape" && !event.defaultPrevented) {
            onClose();
        }
    }

    return (
        <div onKeyDown={press} className="flex min-h-0 flex-1 flex-col">
            <header className="flex items-start justify-between gap-3 px-4 pt-1 pb-3">
                <div className="min-w-0">
                    <h2 className="text-lead font-semibold break-words">{title}</h2>
                    {summary !== undefined && <div className="mt-0.5 text-ink-soft">{summary}</div>}
                </div>
                <Button tone="quiet" icon="close" aria-label="Close details" hinted={false} onClick={onClose} />
            </header>
            <div className="grid min-h-0 flex-1 grid-cols-[minmax(0,1fr)] content-start gap-5 overflow-y-auto px-4 pb-4">
                {children}
            </div>
            {footer !== undefined && footer !== false && (
                <footer className="flex flex-wrap justify-end gap-2 border-t border-rule px-4 py-3">{footer}</footer>
            )}
        </div>
    );
}
