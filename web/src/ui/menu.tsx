import {DropdownMenu as Primitive} from "radix-ui";
import type {ReactElement, ReactNode} from "react";

import {Icon, type IconName} from "./icon";

interface MenuProps {
    readonly trigger: ReactElement;
    readonly align?: "start" | "end";
    readonly children: ReactNode;
}

export function Menu({trigger, align = "end", children}: MenuProps): ReactElement {
    return (
        <Primitive.Root modal={false}>
            <Primitive.Trigger asChild>{trigger}</Primitive.Trigger>
            <Primitive.Portal>
                <Primitive.Content
                    align={align}
                    sideOffset={4}
                    collisionPadding={8}
                    className="z-50 max-h-(--radix-dropdown-menu-content-available-height) max-w-80 min-w-48 overflow-y-auto rounded-md bg-raised p-1 shadow-float data-[state=open]:animate-rise"
                >
                    {children}
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}

interface ItemProps {
    readonly icon?: IconName;
    readonly danger?: boolean;
    readonly checked?: boolean;
    readonly disabled?: boolean;
    readonly note?: string | undefined;
    readonly children: ReactNode;
    readonly onSelect: () => void;
}

export function Item(props: ItemProps): ReactElement {
    const {icon, danger = false, checked, disabled = false, note, children, onSelect} = props;

    return (
        <Primitive.Item
            disabled={disabled}
            onSelect={onSelect}
            className={`flex cursor-pointer items-start gap-2 rounded-sm px-2 py-1.5 outline-none data-disabled:cursor-not-allowed data-disabled:text-ink-mute data-highlighted:bg-hover pointer-coarse:py-2.5 ${danger ? "text-fail" : ""}`}
        >
            {icon !== undefined && <Icon name={icon} className="mt-[3px]" />}
            <span className="min-w-0 flex-1">
                {children}
                {note !== undefined && <span className="block text-note text-ink-mute">{note}</span>}
            </span>
            {checked === true && <Icon name="check" className="mt-[3px]" />}
        </Primitive.Item>
    );
}

export function Heading({children}: {readonly children: ReactNode}): ReactElement {
    return <Primitive.Label className="px-2 pt-1.5 pb-1 text-note text-ink-mute">{children}</Primitive.Label>;
}

export function Divider(): ReactElement {
    return <Primitive.Separator className="-mx-1 my-1 h-px bg-rule" />;
}
