import {Tooltip as Primitive} from "radix-ui";
import type {ReactElement, ReactNode} from "react";

interface TooltipProps {
    readonly content: ReactNode;
    readonly children: ReactElement;
}

export const TooltipProvider = Primitive.Provider;

export function Tooltip({content, children}: TooltipProps): ReactElement {
    return (
        <Primitive.Root>
            <Primitive.Trigger asChild>{children}</Primitive.Trigger>
            <Primitive.Portal>
                <Primitive.Content
                    sideOffset={6}
                    collisionPadding={8}
                    className="z-60 max-w-80 rounded-sm bg-ink px-2.5 py-1.5 text-note text-on-ink shadow-float"
                >
                    {content}
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}
