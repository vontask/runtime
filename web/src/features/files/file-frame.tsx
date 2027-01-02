import type {ReactElement, ReactNode} from "react";

import {Button} from "@/ui/button";
import {Choice} from "@/ui/field";
import type {IconName} from "@/ui/icon";
import {Divider, Item, Menu} from "@/ui/menu";
import {PanelToggle, SplitPane, usePanel, type PanelState} from "@/ui/split-pane";
import {SearchField} from "@/ui/toolbar";

import {useMode, type FileMode} from "./file-mode";

const MODES: readonly {readonly value: FileMode; readonly label: string}[] = [
    {value: "tree", label: "Tree"},
    {value: "explorer", label: "Explorer"},
];

const LIMITS = {initial: 280, minimum: 200, maximum: 560} as const;

interface FrameAction {
    readonly label: string;
    readonly icon: IconName;
    readonly onSelect: () => void;
}

interface FrameProps {
    /** Chooses what is shown, such as the live files or the configuration. */
    readonly lead?: ReactNode;
    /** Says in one line what a change here does. */
    readonly note: ReactNode;
    /** Leaves the note out of a narrow window, where an open file needs the height. */
    readonly brief?: boolean;
    /** A narrow window moves them into a menu, together with the choice of a view. */
    readonly actions?: readonly FrameAction[];
    readonly panel: PanelState;
    readonly tree: ReactNode;
    readonly children: ReactNode;
}

/** The width of the tree, which every place with files shares. */
export function useTreePanel(): PanelState {
    return usePanel("files", LIMITS);
}

/** The bar and the areas that live files and configuration have in common, so switching moves nothing. */
export function FileFrame(props: FrameProps): ReactElement {
    const {lead, note, brief = false, actions = [], panel, tree, children} = props;
    const [mode, selectMode] = useMode();

    return (
        <div className="-mx-4 -mb-4 flex min-h-100 flex-1 flex-col border-t border-rule sm:-mx-6">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-rule bg-ground px-3 py-1.5">
                {mode === "tree" && <PanelToggle label="project tree" panel={panel} />}
                {lead}
                <div
                    className={`min-w-0 flex-1 basis-64 text-note text-ink-soft max-md:order-2 max-md:basis-48 ${brief ? "max-md:hidden" : ""}`}
                >
                    {note}
                </div>
                <span className="flex items-center gap-3 max-md:hidden">
                    {actions.map(({label, icon, onSelect}) => (
                        <Button key={label} small tone="quiet" icon={icon} onClick={onSelect}>{label}</Button>
                    ))}
                    <Choice<FileMode> label="View" value={mode} options={MODES} onChange={selectMode} />
                </span>
                <span className="ml-auto md:hidden">
                    <Menu trigger={<Button small tone="quiet" icon="more" aria-label="View and more" />}>
                        {MODES.map(({value, label}) => (
                            <Item key={value} checked={mode === value} onSelect={() => selectMode(value)}>{label}</Item>
                        ))}
                        {actions.length > 0 && <Divider />}
                        {actions.map(({label, icon, onSelect}) => (
                            <Item key={label} icon={icon} onSelect={onSelect}>{label}</Item>
                        ))}
                    </Menu>
                </span>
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
