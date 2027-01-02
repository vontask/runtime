import type {HTMLAttributes, KeyboardEvent, ReactElement, ReactNode, Ref} from "react";

import {Icon, type IconName} from "./icon";

interface TreeProps extends Omit<HTMLAttributes<HTMLDivElement>, "children"> {
    readonly depth: number;
    readonly icon: IconName;
    readonly label: ReactNode;
    /** Undefined for a row that can hold nothing. */
    readonly open?: boolean | undefined;
    readonly selected?: boolean;
    /** Exactly one row of a tree is reached with Tab. The arrow keys move on from there. */
    readonly focusable?: boolean;
    /** A mark or count at the end of the row. */
    readonly children?: ReactNode;
    readonly ref?: Ref<HTMLDivElement>;
    readonly onToggle?: () => void;
}

const INDENT = 14;

/** One line of a tree. The element around the rows has the role `tree` and handles keys with `handleTreeKeys`. */
export function TreeRow(props: TreeProps): ReactElement {
    const {
        depth, icon, label, open, selected = false, focusable = false, children, className = "", onToggle, ...rest
    } = props;

    return (
        <div
            role="treeitem"
            aria-level={depth + 1}
            aria-expanded={open}
            aria-selected={selected}
            tabIndex={focusable ? 0 : -1}
            {...rest}
            className={`group/row relative flex h-7 items-center gap-1.5 pr-2 -outline-offset-2 pointer-coarse:h-11 ${selected ? "bg-here-wash" : "hover:bg-hover"} ${className}`}
            style={{paddingLeft: `${6 + depth * INDENT}px`}}
        >
            {Array.from({length: depth}, (_, index) => (
                <span
                    key={index}
                    aria-hidden="true"
                    className="absolute inset-y-0 w-px bg-rule"
                    style={{left: `${14 + index * INDENT}px`}}
                />
            ))}
            <span
                aria-hidden="true"
                data-toggle
                className="grid size-4 shrink-0 place-items-center text-ink-mute"
                onClick={event => {
                    if (open !== undefined) {
                        event.stopPropagation();

                        onToggle?.();
                    }
                }}
            >
                {open !== undefined && <Icon name={open ? "down" : "right"} size={12} />}
            </span>
            <Icon name={icon} className={selected ? "text-here" : "text-ink-mute"} />
            <span className="min-w-0 flex-1 truncate">{label}</span>
            {children}
        </div>
    );
}

function pickTarget(rows: readonly HTMLElement[], index: number, key: string): HTMLElement | undefined {
    const row: HTMLElement | undefined = rows[index];
    const level: number = Number(row?.ariaLevel ?? 1);

    switch (key) {
        case "ArrowDown":
            return rows[index + 1];
        case "ArrowUp":
            return rows[index - 1];
        case "Home":
            return rows[0];
        case "End":
            return rows.at(-1);
        case "ArrowRight": {
            const below: HTMLElement | undefined = rows[index + 1];

            return Number(below?.ariaLevel ?? 1) > level ? below : undefined;
        }
        case "ArrowLeft":
            return rows.slice(0, index).findLast(item => Number(item.ariaLevel ?? 1) < level);
        default: {
            const letter: string = key.toLowerCase();

            return [...rows.slice(index + 1), ...rows.slice(0, index)]
                .find(item => item.textContent.trim().toLowerCase().startsWith(letter));
        }
    }
}

const MOVES: readonly string[] = ["ArrowDown", "ArrowUp", "ArrowRight", "ArrowLeft", "Home", "End"];

/** Keyboard movement for an element with the role `tree`. Enter and Space click the row. */
export function handleTreeKeys(event: KeyboardEvent<HTMLElement>): void {
    const {key, target, currentTarget} = event;

    if (!(target instanceof HTMLElement) || target.role !== "treeitem"
        || event.ctrlKey || event.metaKey || event.altKey) {
        return;
    }

    if (key === "Enter" || key === " ") {
        event.preventDefault();

        target.click();

        return;
    }

    if (!MOVES.includes(key) && key.length !== 1) {
        return;
    }

    event.preventDefault();

    const closing: boolean = key === "ArrowLeft" && target.ariaExpanded === "true";

    if (closing || (key === "ArrowRight" && target.ariaExpanded === "false")) {
        target.querySelector<HTMLElement>("[data-toggle]")?.click();

        return;
    }

    const rows: readonly HTMLElement[] = [...currentTarget.querySelectorAll<HTMLElement>("[role=treeitem]")];

    pickTarget(rows, rows.indexOf(target), key)?.focus();
}
