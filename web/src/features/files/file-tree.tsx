import {useEffect, useRef, useState} from "react";
import type {MouseEvent, ReactElement, ReactNode} from "react";

import {Button, Spinner} from "@/ui/button";
import type {IconName} from "@/ui/icon";
import {ContextMenu} from "@/ui/menu";
import {handleTreeKeys, TreeRow} from "@/ui/tree";

import {listRows, type FileNode, type FolderContent} from "./file-nodes";

/** Drawing thousands of rows at once makes the page slow, so a large tree is drawn in parts. */
const ROW_CHUNK = 400;

/** What a tree shows about one entry beside its name. */
export interface NodeLook {
    readonly icon: IconName;
    readonly label?: ReactNode;
    /** Explains the marks in words, as the tooltip of the row. */
    readonly title?: string | undefined;
    readonly marks?: ReactNode;
}

interface TreeProps<T> {
    readonly label: string;
    readonly read: (folder: string) => FolderContent<T>;
    readonly opened: ReadonlySet<string>;
    /** The open entry. */
    readonly selected: string | undefined;
    readonly draw: (node: FileNode<T>, open: boolean) => NodeLook;
    /** The entries of the menu of one node, or of the whole tree when nothing is given. */
    readonly menu: (node: FileNode<T> | undefined) => ReactNode;
    readonly onToggle: (folder: string) => void;
    readonly onOpen: (node: FileNode<T>) => void;
}

/** Opens the menu of a row at its button, so a pointer without a second button reaches the same entries. */
function openMenu(event: MouseEvent<HTMLButtonElement>): void {
    const {right, bottom} = event.currentTarget.getBoundingClientRect();

    event.stopPropagation();

    event.currentTarget.dispatchEvent(new window.MouseEvent("contextmenu", {
        bubbles: true,
        cancelable: true,
        clientX: right,
        clientY: bottom,
    }));
}

/** The files of a place as a tree with keyboard movement and one menu for all its rows. */
export function FileTree<T>(props: TreeProps<T>): ReactElement {
    const {label, read, opened, selected, draw, menu, onToggle, onOpen} = props;
    const [active, setActivePath] = useState<string>();
    const [target, setMenuNode] = useState<FileNode<T>>();
    const [limit, setRowLimit] = useState(ROW_CHUNK);
    const current = useRef<HTMLDivElement>(null);
    const rows = listRows(read, opened);
    const place: number = rows.findIndex(({node}) => node.path === selected);
    const shown = rows.slice(0, Math.max(limit, place + 1));

    const anchor: string | undefined = [active, selected].find(path => shown.some(({node}) => node.path === path))
        ?? shown[0]?.node.path;

    const visible: boolean = place >= 0;

    useEffect(() => {
        if (visible) {
            current.current?.scrollIntoView({block: "nearest"});
        }
    }, [selected, visible]);

    return (
        <ContextMenu items={menu(target)}>
            <div className="min-h-0 flex-1 overflow-auto py-1">
                <div
                    role="tree"
                    aria-label={label}
                    className="min-h-full"
                    onKeyDown={handleTreeKeys}
                    onContextMenuCapture={() => setMenuNode(undefined)}
                >
                    {shown.map(({node, depth, open, state}) => {
                        const {icon, label: text = node.name, title, marks} = draw(node, open === true);
                        const chosen: boolean = node.path === selected;

                        return (
                            <TreeRow
                                key={node.path}
                                ref={chosen ? current : undefined}
                                depth={depth}
                                icon={icon}
                                label={text}
                                title={title}
                                open={open}
                                selected={chosen}
                                focusable={node.path === anchor}
                                data-entry={node.path}
                                onFocus={() => setActivePath(node.path)}
                                onToggle={() => onToggle(node.path)}
                                onClick={() => open === undefined ? onOpen(node) : onToggle(node.path)}
                                onContextMenu={() => setMenuNode(node)}
                            >
                                {state === "pending" && <Spinner />}
                                {state === "failed" && <span className="text-note text-fail">Not readable</span>}
                                {marks}
                                <Button
                                    small
                                    tone="quiet"
                                    icon="more"
                                    // The keyboard and assistive technology open the menu of the row itself.
                                    tabIndex={-1}
                                    aria-hidden="true"
                                    className="-mr-1.5 h-6! max-md:opacity-100 md:opacity-0 md:group-hover/row:opacity-100 md:group-focus-visible/row:opacity-100"
                                    onClick={openMenu}
                                />
                            </TreeRow>
                        );
                    })}
                    {rows.length > shown.length && (
                        <Button small tone="quiet" className="mx-2 my-1" onClick={() => setRowLimit(limit + ROW_CHUNK)}>
                            Show more of {rows.length.toLocaleString("en-AU")}
                        </Button>
                    )}
                </div>
            </div>
        </ContextMenu>
    );
}
