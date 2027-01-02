import type {ReactElement, ReactNode} from "react";

import {Button} from "./button";
import {CONTROL} from "./field";
import {Icon} from "./icon";

interface ToolbarProps {
    readonly label: string;
    readonly children: ReactNode;
    /** Actions at the far end, such as the one that adds something to the list. */
    readonly actions?: ReactNode;
}

/** The search, filters, and actions of a list, directly above it. */
export function Toolbar({label, children, actions}: ToolbarProps): ReactElement {
    return (
        <div role="group" aria-label={label} className="mb-2 flex flex-wrap items-center gap-2">
            {children}
            {actions !== undefined && <div className="ml-auto flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
    );
}

interface SearchProps {
    readonly label: string;
    readonly value: string;
    readonly placeholder?: string;
    readonly className?: string;
    readonly onChange: (value: string) => void;
}

/** Filters a list while typing. Escape clears it. */
export function SearchField(props: SearchProps): ReactElement {
    const {label, value, placeholder = "Search", className = "w-60", onChange} = props;

    return (
        <span className={`relative inline-flex max-w-full items-center ${className}`}>
            <Icon name="search" size={14} className="pointer-events-none absolute left-2 text-ink-mute" />
            <input
                type="search"
                autoComplete="off"
                spellCheck={false}
                aria-label={label}
                placeholder={placeholder}
                value={value}
                onChange={event => onChange(event.target.value)}
                onKeyDown={event => {
                    if (event.key === "Escape" && value !== "") {
                        event.stopPropagation();

                        onChange("");
                    }
                }}
                className={`${CONTROL} h-8 pr-7 pl-7 pointer-coarse:h-10 [&::-webkit-search-cancel-button]:hidden`}
            />
            {value !== "" && (
                <button
                    type="button"
                    aria-label="Clear search"
                    onClick={() => onChange("")}
                    className="absolute right-1 grid size-6 place-items-center rounded-xs text-ink-mute hover:text-ink"
                >
                    <Icon name="close" size={12} />
                </button>
            )}
        </span>
    );
}

interface SelectionProps {
    readonly count: number;
    /** The singular, such as "instance". */
    readonly noun: string;
    /** Needed where the plural takes more than an "s". */
    readonly plural?: string;
    readonly children: ReactNode;
    readonly onClear: () => void;
}

/** Actions for the selected rows. The region stays in the page, so that a changed count is announced. */
export function SelectionBar({count, noun, plural = `${noun}s`, children, onClear}: SelectionProps): ReactElement {
    return (
        <div
            className={count === 0
                ? ""
                : "mb-2 flex min-h-9 flex-wrap items-center gap-2 rounded-sm bg-here-wash py-1 pr-1 pl-3"}
        >
            <span role="status" className="font-medium">
                {count > 0 && `${count} ${count === 1 ? noun : plural} selected`}
            </span>
            {count > 0 && (
                <>
                    <span className="flex flex-wrap items-center gap-1">{children}</span>
                    <Button small tone="quiet" className="ml-auto" onClick={onClear}>Clear</Button>
                </>
            )}
        </div>
    );
}
