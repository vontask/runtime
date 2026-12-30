import {Toast as Primitive} from "radix-ui";
import {createContext, use, useCallback, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {Glyph} from "./status";

interface Message {
    readonly key: number;
    readonly text: string;
    readonly failed: boolean;
}

export type Announce = (text: string, failed?: boolean) => void;

const ToastContext = createContext<Announce | null>(null);

export function useToast(): Announce {
    const announce: Announce | null = use(ToastContext);

    if (announce === null) {
        throw new Error("useToast requires ToastProvider");
    }

    return announce;
}

let sequence = 0;

export function ToastProvider({children}: {readonly children: ReactNode}): ReactElement {
    const [messages, updateMessageList] = useState<readonly Message[]>([]);

    const announce: Announce = useCallback((text, failed = false) => {
        sequence += 1;

        const key: number = sequence;

        updateMessageList(previous => [...previous.slice(-2), {key, text, failed}]);
    }, []);

    function dismiss(key: number): void {
        updateMessageList(previous => previous.filter(message => message.key !== key));
    }

    return (
        <ToastContext value={announce}>
            <Primitive.Provider duration={5000}>
                {children}
                {messages.map(message => (
                    <Primitive.Root
                        key={message.key}
                        duration={message.failed ? 12_000 : 5000}
                        onOpenChange={open => !open && dismiss(message.key)}
                        className="flex items-start gap-2.5 rounded-md bg-raised px-4 py-3 shadow-float data-[state=open]:animate-rise"
                    >
                        <span className="mt-[5px]"><Glyph tone={message.failed ? "failed" : "settled"} /></span>
                        <Primitive.Description className="min-w-0 break-words">{message.text}</Primitive.Description>
                    </Primitive.Root>
                ))}
                <Primitive.Viewport className="fixed right-4 bottom-4 z-60 flex w-[min(24rem,calc(100vw-2rem))] flex-col gap-2 outline-none" />
            </Primitive.Provider>
        </ToastContext>
    );
}
