import {ContextMenu as ContextPrimitive, DropdownMenu as DropdownPrimitive} from "radix-ui";
import {createContext, use} from "react";
import type {MouseEvent, ReactElement, ReactNode} from "react";

import {Icon, type IconName} from "./icon";
import {prefersNative} from "./interaction";

const SURFACE = "z-50 max-w-80 min-w-44 overflow-y-auto rounded-md bg-raised p-1 shadow-float "
    + "data-[state=open]:animate-rise";

const ENTRY = "flex min-h-7 cursor-default items-start gap-2 rounded-sm px-2 py-1 outline-none select-none "
    + "data-disabled:text-ink-mute data-highlighted:bg-hover pointer-coarse:py-2.5";

/** The same entries serve both kinds of menu, whose parts Radix keeps apart. */
const ContextualMenu = createContext(false);

function useParts(): typeof DropdownPrimitive | typeof ContextPrimitive {
    return use(ContextualMenu) ? ContextPrimitive : DropdownPrimitive;
}

interface MenuProps {
    readonly trigger: ReactElement;
    readonly align?: "start" | "end";
    readonly children: ReactNode;
}

export function Menu({trigger, align = "end", children}: MenuProps): ReactElement {
    return (
        <DropdownPrimitive.Root modal={false}>
            <DropdownPrimitive.Trigger asChild>{trigger}</DropdownPrimitive.Trigger>
            <DropdownPrimitive.Portal>
                <DropdownPrimitive.Content
                    align={align}
                    sideOffset={4}
                    collisionPadding={8}
                    className={`${SURFACE} max-h-(--radix-dropdown-menu-content-available-height)`}
                >
                    <ContextualMenu value={false}>{children}</ContextualMenu>
                </DropdownPrimitive.Content>
            </DropdownPrimitive.Portal>
        </DropdownPrimitive.Root>
    );
}

interface ContextProps {
    /** The entries, which are also in a visible menu of the same resource. */
    readonly items: ReactNode;
    readonly disabled?: boolean;
    readonly onOpen?: () => void;
    /** One element that accepts a ref, such as a table row. */
    readonly children: ReactElement;
}

/**
 * Gives a resource a menu of its own. Selected text, links, and fields inside it keep the browser's menu, except for a
 * link marked with `data-resource`, which stands for the resource itself.
 */
export function ContextMenu({items, disabled = false, onOpen, children}: ContextProps): ReactElement {
    function yieldNative(event: MouseEvent): void {
        if (prefersNative(event.nativeEvent)) {
            event.stopPropagation();
        }
    }

    return (
        <ContextPrimitive.Root modal={false} onOpenChange={open => open && onOpen?.()}>
            <ContextPrimitive.Trigger asChild disabled={disabled} onContextMenuCapture={yieldNative}>
                {children}
            </ContextPrimitive.Trigger>
            <ContextPrimitive.Portal>
                <ContextPrimitive.Content
                    collisionPadding={8}
                    className={`${SURFACE} max-h-(--radix-context-menu-content-available-height)`}
                >
                    <ContextualMenu value>{items}</ContextualMenu>
                </ContextPrimitive.Content>
            </ContextPrimitive.Portal>
        </ContextPrimitive.Root>
    );
}

interface ItemProps {
    readonly icon?: IconName;
    readonly danger?: boolean;
    readonly checked?: boolean;
    readonly disabled?: boolean;
    readonly note?: string | undefined;
    /** The keys that do the same, such as "Ctrl S". */
    readonly shortcut?: string;
    readonly children: ReactNode;
    readonly onSelect: () => void;
}

export function Item(props: ItemProps): ReactElement {
    const {icon, danger = false, checked, disabled = false, note, shortcut, children, onSelect} = props;
    const Parts = useParts();

    return (
        <Parts.Item disabled={disabled} onSelect={onSelect} className={`${ENTRY} ${danger ? "text-fail" : ""}`}>
            {icon !== undefined && (
                <Icon name={icon} className={`mt-0.5 ${danger ? "" : "text-ink-mute"}`} />
            )}
            <span className="min-w-0 flex-1">
                {children}
                {note !== undefined && <span className="block text-note text-ink-mute">{note}</span>}
            </span>
            {shortcut !== undefined && <Shortcut keys={shortcut} />}
            {checked === true && <Icon name="check" className="mt-0.5 text-here" />}
        </Parts.Item>
    );
}

interface SubmenuProps {
    readonly icon?: IconName;
    readonly label: string;
    readonly children: ReactNode;
}

export function Submenu({icon, label, children}: SubmenuProps): ReactElement {
    const Parts = useParts();

    return (
        <Parts.Sub>
            <Parts.SubTrigger className={`${ENTRY} data-[state=open]:bg-hover`}>
                {icon !== undefined && <Icon name={icon} className="mt-0.5 text-ink-mute" />}
                <span className="min-w-0 flex-1">{label}</span>
                <Icon name="right" className="mt-0.5 text-ink-mute" />
            </Parts.SubTrigger>
            <Parts.Portal>
                <Parts.SubContent sideOffset={2} collisionPadding={8} className={SURFACE}>{children}</Parts.SubContent>
            </Parts.Portal>
        </Parts.Sub>
    );
}

export function Heading({children}: {readonly children: ReactNode}): ReactElement {
    const Parts = useParts();

    return <Parts.Label className="px-2 pt-1.5 pb-1 text-note text-ink-mute select-none">{children}</Parts.Label>;
}

export function Divider(): ReactElement {
    const Parts = useParts();

    return <Parts.Separator className="-mx-1 my-1 h-px bg-rule" />;
}

const APPLE: boolean = /Mac|iPhone|iPad/.test(navigator.userAgent);

/** Writes a shortcut the way the reader's system does. "Ctrl" becomes the command key on a Mac. */
export function Shortcut({keys}: {readonly keys: string}): ReactElement {
    return (
        <kbd className="ml-4 shrink-0 self-center font-sans text-tiny text-ink-mute">
            {APPLE ? keys.replace("Ctrl ", "⌘") : keys}
        </kbd>
    );
}
