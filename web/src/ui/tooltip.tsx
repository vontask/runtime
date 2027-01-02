import {Tooltip as Primitive} from "radix-ui";
import type {ReactElement, ReactNode} from "react";

interface TooltipProps {
    readonly content: ReactNode;
    readonly side?: "top" | "right" | "bottom" | "left";
    readonly children: ReactElement;
}

export const TooltipProvider = Primitive.Provider;

export function Tooltip({content, side = "top", children}: TooltipProps): ReactElement {
    return (
        <Primitive.Root>
            <Primitive.Trigger asChild>{children}</Primitive.Trigger>
            <Primitive.Portal>
                <Primitive.Content
                    side={side}
                    sideOffset={6}
                    collisionPadding={8}
                    className="pointer-events-none z-60 max-w-80 rounded-sm bg-ink px-2 py-1 text-note text-on-ink select-none"
                >
                    {content}
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}
