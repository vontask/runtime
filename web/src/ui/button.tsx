import type {ButtonHTMLAttributes, ReactElement, Ref} from "react";

import {Icon, type IconName} from "./icon";
import {Tooltip, TooltipProvider} from "./tooltip";

export type ButtonTone = "primary" | "plain" | "quiet" | "danger";

const BASE = "inline-flex shrink-0 items-center justify-center gap-1.5 rounded-sm font-medium whitespace-nowrap "
    + "transition-colors duration-100 disabled:cursor-not-allowed aria-disabled:cursor-not-allowed "
    + "aria-disabled:opacity-50";

const TONES: Readonly<Record<ButtonTone, string>> = {
    primary: "bg-action text-on-action hover:bg-action-hover disabled:bg-hover disabled:text-ink-mute",
    plain: "bg-raised text-ink inset-ring inset-ring-line hover:bg-hover hover:inset-ring-edge disabled:opacity-50",
    quiet: "text-ink-soft hover:bg-hover hover:text-ink aria-expanded:bg-hover aria-expanded:text-ink "
        + "disabled:opacity-50",
    danger: "bg-fail-wash text-fail inset-ring inset-ring-fail/40 hover:bg-fail hover:text-sheet disabled:opacity-50",
};

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
    readonly tone?: ButtonTone;
    readonly icon?: IconName | undefined;
    readonly busy?: boolean;
    readonly small?: boolean;
    /** Off where the button takes focus by itself, because its open tooltip would take the first Escape. */
    readonly hinted?: boolean;
    /**
     * Why the action is not possible at the moment. The button stays in the tab order but does nothing, and its tooltip
     * gives the reason.
     */
    readonly reason?: string | undefined;
    readonly ref?: Ref<HTMLButtonElement>;
}

export function buttonClass(tone: ButtonTone = "plain", small = false): string {
    const size: string = small ? "h-7 px-2 pointer-coarse:h-9" : "h-8 px-3 pointer-coarse:h-10";

    return `${BASE} ${TONES[tone]} ${size}`;
}

export function Button(props: ButtonProps): ReactElement {
    const {tone = "plain", icon, busy = false, small = false, hinted = true, reason, ...remaining} = props;
    const {className, children, disabled, ...rest} = remaining;

    const label: string | undefined = rest["aria-label"];

    const button: ReactElement = (
        <button
            type="button"
            aria-busy={busy || undefined}
            disabled={disabled || busy}
            className={`${buttonClass(tone, small)} ${children === undefined ? "aspect-square px-0!" : ""} ${className ?? ""}`}
            {...rest}
            {...(reason === undefined ? {} : {"aria-disabled": true, onClick: undefined})}
        >
            {busy ? <Spinner /> : icon !== undefined && <Icon name={icon} />}
            {children}
        </button>
    );

    if (reason !== undefined) {
        return <TooltipProvider delayDuration={200}><Tooltip content={reason}>{button}</Tooltip></TooltipProvider>;
    }

    // An icon alone has to be explained. Its own provider keeps the button usable outside the shell, as in tests.
    return hinted && children === undefined && label !== undefined
        ? <TooltipProvider delayDuration={500}><Tooltip content={label}>{button}</Tooltip></TooltipProvider>
        : button;
}

export function Spinner(): ReactElement {
    return (
        <svg aria-hidden="true" viewBox="0 0 16 16" width="16" height="16" className="shrink-0 animate-turn">
            <path d="M8 2.500a5.500 5.500 0 1 1-5.500 5.500" fill="none" stroke="currentColor" strokeWidth="1.600" />
        </svg>
    );
}
