import {Dialog as Primitive} from "radix-ui";
import type {FormEvent, ReactElement, ReactNode} from "react";

import {Button, type ButtonTone} from "./button";
import {Refusal} from "./notice";

interface DialogProps {
    readonly open: boolean;
    readonly title: string;
    readonly summary?: ReactNode;
    readonly wide?: boolean;
    readonly children: ReactNode;
    readonly onClose: () => void;
}

export function Dialog({open, title, summary, wide = false, children, onClose}: DialogProps): ReactElement {
    return (
        <Primitive.Root open={open} onOpenChange={next => !next && onClose()}>
            <Primitive.Portal>
                <Primitive.Overlay className="fixed inset-0 z-40 bg-veil" />
                <Primitive.Content
                    aria-describedby={undefined}
                    className={`fixed inset-x-0 bottom-0 z-50 flex max-h-[92dvh] flex-col bg-raised shadow-float data-[state=open]:animate-rise sm:inset-x-auto sm:top-[12dvh] sm:bottom-auto sm:left-1/2 sm:max-h-[78dvh] sm:-translate-x-1/2 sm:rounded-md ${wide ? "sm:w-[min(56rem,94vw)]" : "sm:w-[min(30rem,94vw)]"}`}
                >
                    <header className="flex items-start justify-between gap-4 px-5 pt-4 pb-3">
                        <div>
                            <Primitive.Title className="text-lead font-semibold">{title}</Primitive.Title>
                            {summary !== undefined && <div className="mt-0.5 text-ink-soft">{summary}</div>}
                        </div>
                        <Primitive.Close asChild>
                            <Button tone="quiet" icon="close" aria-label="Close" className="-mr-2" />
                        </Primitive.Close>
                    </header>
                    {children}
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}

interface FormProps {
    readonly action: string;
    readonly tone?: ButtonTone;
    readonly busy: boolean;
    readonly blocked?: boolean;
    readonly error: unknown;
    readonly children: ReactNode;
    readonly onSubmit: () => void;
    readonly onCancel?: () => void;
    /** Replaces "Cancel" where that word would be mistaken for the action. */
    readonly dismissal?: string;
}

/** The body and footer shared by every dialog that submits something. */
export function Form(props: FormProps): ReactElement {
    const {action, tone = "primary", busy, blocked = false, error, children, onSubmit, onCancel} = props;
    const {dismissal = "Cancel"} = props;

    function submit(event: FormEvent): void {
        event.preventDefault();
        event.stopPropagation();

        if (!busy && !blocked) {
            onSubmit();
        }
    }

    return (
        <form onSubmit={submit} className="flex min-h-0 flex-col">
            <div className="grid min-h-0 grid-cols-[minmax(0,1fr)] gap-4 overflow-y-auto px-5 pt-1 pb-5">
                {children}
                <Refusal error={error} />
            </div>
            <footer className="flex justify-end gap-2 border-t border-rule px-5 py-3">
                {onCancel !== undefined && <Button tone="quiet" onClick={onCancel}>{dismissal}</Button>}
                <Button type="submit" tone={tone} busy={busy} disabled={blocked}>{action}</Button>
            </footer>
        </form>
    );
}
