import {useRef, useState} from "react";
import type {ReactElement, ReactNode, RefObject} from "react";

import type {CodeHandle} from "./code-view";
import {ContextMenu, Divider, Item} from "./menu";
import {useToast} from "./toast";

interface MenuProps {
    /** The open editor. Empty until its code has loaded. */
    readonly editor: RefObject<CodeHandle | undefined>;
    readonly writable: boolean;
    /** What can be done to the file itself, which a visible menu beside the editor also holds. */
    readonly items?: ReactNode;
    /** One element that accepts a ref. */
    readonly children: ReactElement;
}

/** The menu of a code editor: what people do with its text, and then what they do with its file. */
export function CodeMenu({editor, writable, items, children}: MenuProps): ReactElement {
    const [selected, setTextSelected] = useState(false);
    const chosen = useRef<() => void>(undefined);
    const announce = useToast();

    /** Waits until the menu has closed, because closing returns the focus to where it was before. */
    function schedule(action: (handle: CodeHandle) => void): void {
        chosen.current = () => editor.current !== undefined && action(editor.current);
    }

    function copy(handle: CodeHandle, removing: boolean): void {
        void writeClipboard(handle.copy()).then(stored => {
            if (!stored) {
                announce("The browser did not allow copying. Use the keyboard shortcut instead.", true);
            } else if (removing) {
                handle.replace("");
            }
        });

        handle.focus();
    }

    function paste(handle: CodeHandle): void {
        handle.focus();

        void readClipboard().then(text => {
            if (text === undefined) {
                announce("The browser did not allow reading the clipboard. Use the keyboard shortcut instead.", true);
            } else {
                handle.replace(text);
            }
        });
    }

    return (
        <ContextMenu
            onOpen={() => {
                chosen.current = undefined;

                setTextSelected(editor.current !== undefined && editor.current.copy() !== "");
            }}
            onClose={event => {
                if (chosen.current !== undefined) {
                    event.preventDefault();

                    chosen.current();
                }
            }}
            items={(
                <>
                    {writable && (
                        <Item
                            disabled={!selected}
                            shortcut="Ctrl X"
                            onSelect={() => schedule(handle => copy(handle, true))}
                        >
                            Cut
                        </Item>
                    )}
                    <Item
                        disabled={!selected}
                        shortcut="Ctrl C"
                        onSelect={() => schedule(handle => copy(handle, false))}
                    >
                        Copy
                    </Item>
                    {writable && <Item shortcut="Ctrl V" onSelect={() => schedule(paste)}>Paste</Item>}
                    <Item shortcut="Ctrl A" onSelect={() => schedule(handle => handle.select())}>Select all</Item>
                    <Divider />
                    <Item icon="search" shortcut="Ctrl F" onSelect={() => schedule(handle => handle.find())}>Find</Item>
                    {Boolean(items) && <Divider />}
                    {items}
                </>
            )}
        >
            {children}
        </ContextMenu>
    );
}

/** Whether the text was stored. A page without a secure connection has no clipboard at all. */
async function writeClipboard(text: string): Promise<boolean> {
    try {
        await navigator.clipboard.writeText(text);

        return true;
    } catch {
        return false;
    }
}

/** The text on the clipboard, or nothing if the browser or the reader refuses. */
async function readClipboard(): Promise<string | undefined> {
    try {
        return await navigator.clipboard.readText();
    } catch {
        return undefined;
    }
}
