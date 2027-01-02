import {useCallback, useEffect, useEffectEvent, useLayoutEffect, useMemo, useRef, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ConsoleRow} from "./console-buffer";
import {OutputRow} from "./output-row";

/** The height of one line, which matches the `code` step of the type scale. */
const LINE_HEIGHT = 20;

/** The height reserved above the first row for what can be done there. */
const LEAD_HEIGHT = 44;

/** The space between the rows and both edges. */
const EDGE_HEIGHT = 6;

/** Rows drawn beyond each edge, so that a small movement needs no new ones. */
const OVERSCAN = 12;

/** The space beside the text: the padding, the mark of the error stream, and the time with its gap. */
const EDGE_WIDTH = 24;

const TIME_CELLS = 8;

const TIME_GAP = 12;

/** The row at the top edge of what is visible, and how far it is scrolled past that edge. */
interface Anchor {
    readonly key: number;
    readonly offset: number;
}

interface Frame {
    readonly width: number;
    readonly height: number;
    readonly cell: number;
}

/** Used until the element has been measured, which happens before it is first painted. */
const EMPTY_FRAME: Frame = {width: 800, height: 600, cell: 8};

/** Heights that differed from their estimate. Older ones belong to rows that are long out of sight. */
const HEIGHT_LIMIT = 2000;

function estimateHeight(row: ConsoleRow, columns: number): number {
    return LINE_HEIGHT * ("cells" in row ? Math.max(1, Math.ceil(row.cells / columns)) : 1.5);
}

/** Finds the last row that starts at or before a distance from the top. */
function findRow(tops: Float64Array, distance: number): number {
    let low = 0;
    let high: number = tops.length - 2;

    while (low < high) {
        const middle: number = Math.ceil((low + high) / 2);

        if ((tops[middle] ?? 0) <= distance) {
            low = middle;
        } else {
            high = middle - 1;
        }
    }

    return Math.max(0, low);
}

/** The most rows that stay drawn because they are selected. Beyond that, a selection ends where the reader scrolled. */
const HELD_LIMIT = 3000;

/** The rows in which a selection starts and ends, in the order in which it was made. */
type HeldRows = readonly [number, number];

function findKey(container: HTMLElement | null, node: Node | null | undefined): number | undefined {
    const element: Element | null | undefined = node instanceof Element ? node : node?.parentElement;
    const row: HTMLElement | null | undefined = element?.closest<HTMLElement>("[data-key]");

    return row !== null && row !== undefined && container?.contains(row) === true
        ? Number(row.dataset["key"])
        : undefined;
}

interface OutputProps {
    readonly label: string;
    readonly rows: readonly ConsoleRow[];
    readonly following: boolean;
    readonly timed: boolean;
    readonly needle?: string;
    /** Begins at the row with this position and marks it. */
    readonly focus?: number | undefined;
    /** Stands above the oldest row. */
    readonly lead?: ReactNode;
    /** Stands in for the rows while there are none. */
    readonly empty: ReactNode;
    readonly onFollow?: ((following: boolean) => void) | undefined;
    readonly onPick?: ((position: number) => void) | undefined;
}

/**
 * Draws only the rows in sight. Heights are estimated from the length of each line and corrected once a row has been
 * drawn. While the reader does not follow, the row at the top edge stays where it is, whatever is added around it.
 */
export function ConsoleOutput(props: OutputProps): ReactElement {
    const {label, rows, following, timed, needle = "", focus, lead, empty, onFollow, onPick} = props;
    const scroller = useRef<HTMLDivElement>(null);
    const ruler = useRef<HTMLSpanElement>(null);
    const [frame, setOutputFrame] = useState<Frame>(EMPTY_FRAME);
    const [anchor, setTopAnchor] = useState<Anchor>();
    const [heights, setRowHeights] = useState<ReadonlyMap<number, number>>(new Map());
    const [held, setHeldRows] = useState<HeldRows>();

    const reserved: number = EDGE_WIDTH + (timed || onPick !== undefined ? TIME_CELLS * frame.cell + TIME_GAP : 0);
    const columns: number = Math.max(1, Math.floor((frame.width - reserved) / frame.cell));

    const tops: Float64Array = useMemo(() => {
        const result = new Float64Array(rows.length + 1);

        rows.forEach((row, index) => {
            result[index + 1] = (result[index] ?? 0) + (heights.get(row.key) ?? estimateHeight(row, columns));
        });

        return result;
    }, [rows, columns, heights]);

    const head: number = EDGE_HEIGHT + (lead === undefined ? 0 : LEAD_HEIGHT);
    const total: number = tops[rows.length] ?? 0;
    const lowest: number = Math.max(0, head + total + EDGE_HEIGHT - frame.height);

    const top: number = useMemo(() => {
        if (following) {
            return lowest;
        }

        const index: number = anchor === undefined
            ? rows.findIndex(row => "position" in row && row.position === focus)
            : rows.findIndex(row => row.key === anchor.key);

        if (index === -1) {
            return lowest;
        }

        const offset: number = anchor?.offset ?? -frame.height / 3;

        return Math.max(0, Math.min(lowest, head + (tops[index] ?? 0) + offset));
    }, [following, anchor, focus, rows, tops, head, lowest, frame.height]);

    let first: number = Math.max(0, findRow(tops, top - head) - OVERSCAN);
    let last: number = Math.min(rows.length, findRow(tops, top - head + frame.height) + 1 + OVERSCAN);

    // A row that is removed takes its part of the selection with it, so selected rows stay while the reader scrolls.
    for (const key of held ?? []) {
        const index: number = rows.findIndex(row => row.key === key);

        if (index !== -1 && Math.max(last, index + 1) - Math.min(first, index) <= HELD_LIMIT) {
            first = Math.min(first, index);
            last = Math.max(last, index + 1);
        }
    }

    const [sizes] = useState(() => new ResizeObserver(entries => {
        setRowHeights(previous => {
            let next: Map<number, number> | undefined;

            for (const {target, borderBoxSize} of entries) {
                const {key = "", estimate = ""} = (target as HTMLElement).dataset;
                const height: number = borderBoxSize[0]?.blockSize ?? 0;
                const known: number = previous.get(Number(key)) ?? Number(estimate);

                // A row that has just been removed reports no height.
                if (height > 0 && target.isConnected && Math.abs(known - height) > 0.5) {
                    next ??= new Map([...previous].slice(-HEIGHT_LIMIT));

                    next.set(Number(key), height);
                }
            }

            return next ?? previous;
        });
    }));

    const observe = useCallback((element: HTMLElement | null) => {
        if (element === null) {
            return;
        }

        sizes.observe(element);

        return () => sizes.unobserve(element);
    }, [sizes]);

    useEffect(() => {
        const element: HTMLDivElement | null = scroller.current;

        if (element === null) {
            return;
        }

        const observer = new ResizeObserver(() => {
            const cell: number = (ruler.current?.getBoundingClientRect().width ?? 0) / 100;
            const {clientWidth: width, clientHeight: height} = element;

            setOutputFrame({width, height, cell: cell || EMPTY_FRAME.cell});

            // Lines wrap elsewhere at another width, so what was measured no longer holds.
            setRowHeights(previous => previous.size === 0 ? previous : new Map());
        });

        observer.observe(element);

        return () => observer.disconnect();
    }, []);

    useLayoutEffect(() => {
        const element: HTMLDivElement | null = scroller.current;

        if (element === null) {
            return;
        }

        const target: number = following ? element.scrollHeight - element.clientHeight : top;

        if (Math.abs(element.scrollTop - target) >= 1) {
            element.scrollTop = target;
        }
    });

    function handleScroll(): void {
        const element: HTMLDivElement | null = scroller.current;

        if (element === null) {
            return;
        }

        const {scrollTop, scrollHeight, clientHeight} = element;
        const settled: boolean = scrollHeight - scrollTop - clientHeight < 4;
        const index: number = findRow(tops, scrollTop - head);
        const row: ConsoleRow | undefined = rows[index];

        if (row !== undefined) {
            const offset: number = scrollTop - head - (tops[index] ?? 0);

            setTopAnchor(previous => previous?.key === row.key && previous.offset === offset
                ? previous
                : {key: row.key, offset});
        }

        if (settled !== following) {
            onFollow?.(settled);
        }
    }

    /** Moving output cannot be selected, so a selection holds the rest still from its first character. */
    const inspectSelection = useEffectEvent(() => {
        const selection: Selection | null = getSelection();
        const from: number | undefined = findKey(scroller.current, selection?.anchorNode);
        const to: number | undefined = findKey(scroller.current, selection?.focusNode);

        if (selection === null || selection.isCollapsed || (from === undefined && to === undefined)) {
            setHeldRows(undefined);

            return;
        }

        const start: number = from ?? to ?? 0;
        const end: number = to ?? start;

        setHeldRows(previous => previous?.[0] === start && previous[1] === end ? previous : [start, end]);

        if (following) {
            handleScroll();
            onFollow?.(false);
        }
    });

    useEffect(() => {
        document.addEventListener("selectionchange", inspectSelection);

        return () => document.removeEventListener("selectionchange", inspectSelection);
    }, []);

    return (
        <div
            ref={scroller}
            role="log"
            aria-label={label}
            aria-live="off"
            tabIndex={0}
            onScroll={handleScroll}
            className="relative min-h-0 flex-1 overflow-x-hidden overflow-y-auto bg-sunk py-1.5 font-mono text-code [overflow-anchor:none] focus-visible:-outline-offset-2"
        >
            <span ref={ruler} aria-hidden="true" className="invisible absolute whitespace-pre">{"0".repeat(100)}</span>
            {lead !== undefined && <div className="flex h-11 items-center px-3 font-sans">{lead}</div>}
            {rows.length === 0 && <div className="px-4 py-3 font-sans text-base text-ink-soft">{empty}</div>}
            <div style={{paddingTop: tops[first], paddingBottom: total - (tops[last] ?? total)}}>
                {rows.slice(first, last).map(row => (
                    <OutputRow
                        key={row.key}
                        row={row}
                        estimate={estimateHeight(row, columns)}
                        timed={timed}
                        focused={focus !== undefined && "position" in row && row.position === focus}
                        needle={needle}
                        observe={observe}
                        onPick={onPick}
                    />
                ))}
            </div>
        </div>
    );
}
