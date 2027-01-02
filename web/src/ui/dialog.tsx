import {Dialog as Primitive} from "radix-ui";
import {useState, type FormEvent, type ReactElement, type ReactNode} from "react";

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

/** What held focus when a dialog opened. A menu item is gone by the time it closes, so its trigger stands in. */
function findOpener(): HTMLElement | null {
    const focused: Element | null = document.activeElement;
    const menu: Element | null | undefined = focused?.closest("[role=menu]");

    if (menu !== null && menu !== undefined) {
        return document.getElementById(menu.getAttribute("aria-labelledby") ?? "");
    }

    return focused instanceof HTMLElement ? focused : null;
}

/** Radix returns focus only to its own trigger, which a dialog opened from code does not have. */
export function useReturnFocus(open: boolean): (event: Event) => void {
    const [opener, setOpener] = useState<HTMLElement | null>(() => open ? findOpener() : null);
    const [shown, setShown] = useState(open);

    if (open !== shown) {
        setShown(open);

        if (open) {
            setOpener(findOpener());
        }
    }

    return event => {
        const present: boolean = opener?.isConnected === true;
        const target: HTMLElement | null = present ? opener : document.getElementById("content");

        event.preventDefault();

        // Whatever replaced the opener may have taken the focus already.
        if (present || document.activeElement === document.body) {
            target?.focus();
        }
    };
}

export function Dialog({open, title, summary, wide = false, children, onClose}: DialogProps): ReactElement {
    const returnFocus = useReturnFocus(open);

    return (
        <Primitive.Root open={open} onOpenChange={next => !next && onClose()}>
            <Primitive.Portal>
                <Primitive.Overlay className="fixed inset-0 z-40 bg-veil" />
                <Primitive.Content
                    aria-describedby={undefined}
                    onCloseAutoFocus={returnFocus}
                    className={`fixed inset-x-0 bottom-0 z-50 flex max-h-[92dvh] flex-col bg-raised shadow-float outline-none data-[state=open]:animate-rise sm:inset-x-auto sm:top-[12dvh] sm:bottom-auto sm:left-1/2 sm:max-h-[78dvh] sm:-translate-x-1/2 sm:rounded-md ${wide ? "sm:w-[min(56rem,94vw)]" : "sm:w-[min(30rem,94vw)]"}`}
                >
                    <header className="flex items-start justify-between gap-4 px-4 pt-3.5 pb-2.5">
                        <div>
                            <Primitive.Title className="text-lead font-semibold">{title}</Primitive.Title>
                            {summary !== undefined && <div className="mt-0.5 text-ink-soft">{summary}</div>}
                        </div>
                        <Primitive.Close asChild>
                            <Button tone="quiet" icon="close" aria-label="Close" hinted={false} className="-mt-1 -mr-2" />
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
            <div className="grid min-h-0 grid-cols-[minmax(0,1fr)] gap-3.5 overflow-y-auto px-4 pt-1 pb-4">
                {children}
                <Refusal error={error} />
            </div>
            <footer className="flex justify-end gap-2 border-t border-rule px-4 py-2.5">
                {onCancel !== undefined && <Button tone="quiet" onClick={onCancel}>{dismissal}</Button>}
                <Button type="submit" tone={tone} busy={busy} disabled={blocked}>{action}</Button>
            </footer>
        </form>
    );
}
