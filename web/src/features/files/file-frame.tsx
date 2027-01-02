import type {ReactElement, ReactNode} from "react";

import {Choice} from "@/ui/field";
import {PanelToggle, SplitPane, usePanel, type PanelState} from "@/ui/split-pane";
import {SearchField} from "@/ui/toolbar";

import {useMode, type FileMode} from "./file-mode";

const LIMITS = {initial: 280, minimum: 200, maximum: 560} as const;

interface FrameProps {
    /** Chooses what is shown, such as the live files or the configuration. */
    readonly lead?: ReactNode;
    /** Says in one line what a change here does. */
    readonly note: ReactNode;
    readonly actions?: ReactNode;
    readonly panel: PanelState;
    readonly tree: ReactNode;
    readonly children: ReactNode;
}

/** The width of the tree, which every place with files shares. */
export function useTreePanel(): PanelState {
    return usePanel("files", LIMITS);
}

/** The bar and the areas that live files and configuration have in common, so switching moves nothing. */
export function FileFrame({lead, note, actions, panel, tree, children}: FrameProps): ReactElement {
    const [mode, selectMode] = useMode();

    return (
        <div className="-mx-4 -mb-4 flex min-h-100 flex-1 flex-col border-t border-rule sm:-mx-6">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-rule bg-ground px-3 py-1.5">
                {mode === "tree" && <PanelToggle label="project tree" panel={panel} />}
                {lead}
                <div className="min-w-0 flex-1 basis-64 text-note text-ink-soft">{note}</div>
                {actions}
                <Choice<FileMode>
                    label="View"
                    value={mode}
                    options={[{value: "tree", label: "Tree"}, {value: "explorer", label: "Explorer"}]}
                    onChange={selectMode}
                />
            </div>
            {mode === "tree"
                ? <SplitPane label="Project tree" panel={panel} pane={tree}>{children}</SplitPane>
                : <div className="flex min-h-0 min-w-0 flex-1 flex-col">{children}</div>}
        </div>
    );
}

interface FilterProps {
    readonly value: string;
    readonly actions?: ReactNode;
    readonly onChange: (value: string) => void;
}

/** The head of the tree, which finds files by any part of their path. */
export function TreeFilter({value, actions, onChange}: FilterProps): ReactElement {
    return (
        <div className="flex items-center gap-1 border-b border-rule p-1.5">
            <SearchField label="Find a file" placeholder="Find a file" value={value} className="flex-1" onChange={onChange} />
            {actions}
        </div>
    );
}
