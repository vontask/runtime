import {Popover as Primitive} from "radix-ui";
import type {ReactElement, ReactNode} from "react";

interface PopoverProps {
    /** Names the panel for assistive technology. */
    readonly label: string;
    readonly trigger: ReactElement;
    readonly align?: "start" | "center" | "end";
    readonly open?: boolean;
    readonly onChange?: (open: boolean) => void;
    readonly children: ReactNode;
}

/** A glance at details without leaving the page. Work that takes longer belongs in a panel. */
export function Popover({label, trigger, align = "start", open, onChange, children}: PopoverProps): ReactElement {
    return (
        <Primitive.Root
            {...(open === undefined ? {} : {open})}
            {...(onChange === undefined ? {} : {onOpenChange: onChange})}
        >
            <Primitive.Trigger asChild>{trigger}</Primitive.Trigger>
            <Primitive.Portal>
                <Primitive.Content
                    aria-label={label}
                    align={align}
                    sideOffset={4}
                    collisionPadding={8}
                    className="z-50 max-h-(--radix-popover-content-available-height) max-w-[min(28rem,calc(100vw-1rem))] min-w-52 overflow-y-auto rounded-md bg-raised p-3 shadow-float outline-none data-[state=open]:animate-rise"
                >
                    {children}
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}
