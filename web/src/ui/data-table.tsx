import {useMemo, useRef} from "react";
import type {ReactElement, ReactNode} from "react";

import {usePreference} from "@/app/preference";

import {Button} from "./button";
import {Tick} from "./field";
import {Icon} from "./icon";
import {ContextMenu, Menu} from "./menu";

type SortValue = string | number | undefined;

export interface Column<Row> {
    readonly key: string;
    readonly label: string;
    readonly render: (row: Row) => ReactNode;
    /** What the column sorts by. Without it the column cannot be sorted. Rows without a value come last. */
    readonly sort?: (row: Row) => SortValue;
    /** Aligns numbers at the end, so their digits line up. */
    readonly numeric?: boolean;
    /** Leaves the label out on phones, for content that explains itself, such as buttons. */
    readonly plain?: boolean;
    /** Leaves the column out of windows narrower than this. */
    readonly above?: "md" | "lg" | "xl" | "2xl";
}

export interface RowGroup {
    readonly key: string;
    readonly label: string;
}

interface TableProps<Row> {
    readonly label: string;
    readonly rows: readonly Row[];
    readonly columns: readonly Column<Row>[];
    readonly identify: (row: Row) => string;
    /** The name of a row, for the labels of its checkbox and its menu. */
    readonly describe: (row: Row) => string;
    /** The column that sorts at first. Prefix it with a minus sign for descending order. */
    readonly order?: string;
    /** Remembers the order under this name. Lists with the same columns can share it. */
    readonly memory?: string;
    /** Draws only the first rows in the current order, because thousands at once make the page slow. */
    readonly limit?: number;
    readonly selected?: ReadonlySet<string>;
    readonly onSelect?: (selected: ReadonlySet<string>) => void;
    /** Whether a row can be selected. Without it every row can. */
    readonly selectable?: (row: Row) => boolean;
    /** Puts rows under headings, which are in the order of their labels. */
    readonly group?: ((row: Row) => RowGroup) | undefined;
    /** The entries of a row's menu, shown behind its button and on a right click. */
    readonly menu?: (row: Row) => ReactNode;
}

const COLLATOR = new Intl.Collator("en-AU", {numeric: true, sensitivity: "base"});

interface Cluster<Row> extends RowGroup {
    readonly rows: readonly Row[];
}

function clusterRows<Row>(rows: readonly Row[], group: (row: Row) => RowGroup): readonly Cluster<Row>[] {
    const clusters = new Map<string, {readonly key: string; readonly label: string; readonly rows: Row[]}>();

    for (const row of rows) {
        const {key, label} = group(row);
        const cluster = clusters.get(key) ?? {key, label, rows: []};

        cluster.rows.push(row);
        clusters.set(key, cluster);
    }

    return [...clusters.values()].sort((left, right) => COLLATOR.compare(left.label, right.label));
}

const ABOVE = {md: "max-md:hidden", lg: "max-lg:hidden", xl: "max-xl:hidden", "2xl": "max-[96rem]:hidden"} as const;

function compareValues(left: SortValue, right: SortValue, sign: number): number {
    if (left === undefined || right === undefined) {
        return Number(left === undefined) - Number(right === undefined);
    }

    return sign * (typeof left === "number" && typeof right === "number"
        ? left - right
        : COLLATOR.compare(String(left), String(right)));
}

function classCell<Row>({numeric = false, above}: Column<Row>): string {
    return `${numeric ? "sm:text-right" : ""} ${above === undefined ? "" : ABOVE[above]}`;
}

/** A list with columns that sorts, selects, and offers each row's actions. On a phone each row becomes a block. */
export function DataTable<Row>(props: TableProps<Row>): ReactElement {
    const {label, rows, columns, identify, describe, order = "", memory, limit, selected, onSelect, menu} = props;
    const {selectable, group} = props;
    const [stored, storeOrder] = usePreference(`order.${memory ?? label}`);
    const anchor = useRef<string>(undefined);
    const current: string = stored ?? order;
    const falling: boolean = current.startsWith("-");
    const sorting: string = falling ? current.slice(1) : current;

    const sorted: readonly Row[] = useMemo(() => {
        const sort = columns.find(column => column.key === sorting)?.sort;

        const ordered: readonly Row[] = sort === undefined
            ? rows
            : rows.toSorted((left, right) => compareValues(sort(left), sort(right), falling ? -1 : 1));

        return limit === undefined ? ordered : ordered.slice(0, limit);
    }, [rows, columns, sorting, falling, limit]);

    const clusters: readonly Cluster<Row>[] = group === undefined
        ? [{key: "", label: "", rows: sorted}]
        : clusterRows(sorted, group);

    // Ranges follow the order on screen, which groups change.
    const keys: readonly string[] = clusters.flatMap(cluster => cluster.rows)
        .filter(row => selectable?.(row) !== false)
        .map(identify);

    const width: number = columns.length + Number(onSelect !== undefined) + Number(menu !== undefined);
    const count: number = keys.filter(key => selected?.has(key) === true).length;

    function choose(key: string, chosen: boolean, extend: boolean): void {
        const next = new Set(selected);
        const from: number = extend && anchor.current !== undefined ? keys.indexOf(anchor.current) : -1;
        const to: number = keys.indexOf(key);
        const range: readonly string[] = from < 0 ? [key] : keys.slice(Math.min(from, to), Math.max(from, to) + 1);

        for (const item of range) {
            if (chosen) {
                next.add(item);
            } else {
                next.delete(item);
            }
        }

        anchor.current = key;

        onSelect?.(next);
    }

    function chooseAll(): void {
        const next = new Set(selected);

        keys.forEach(key => count === keys.length ? next.delete(key) : next.add(key));

        onSelect?.(next);
    }

    function drawHeading(column: Column<Row>): ReactElement {
        const {key, label: text, sort} = column;
        const active: boolean = sort !== undefined && sorting === key;
        const direction = falling ? "descending" : "ascending";

        return (
            <th key={key} scope="col" aria-sort={active ? direction : undefined} className={classCell(column)}>
                {sort === undefined
                    ? text
                    : (
                        <button
                            type="button"
                            onClick={() => storeOrder(active && !falling ? `-${key}` : key)}
                            className="group/sort inline-flex h-6 items-center gap-1 rounded-xs hover:text-ink"
                        >
                            {text}
                            <Icon
                                name={active && falling ? "down" : "up"}
                                size={12}
                                className={active ? "text-ink" : "opacity-0 group-hover/sort:opacity-60"}
                            />
                        </button>
                    )}
            </th>
        );
    }

    function drawRow(row: Row): ReactElement {
        const key: string = identify(row);
        const name: string = describe(row);
        const chosen: boolean = selected?.has(key) === true;
        const items: ReactNode = menu?.(row);
        const actionable: boolean = items !== undefined && items !== null && items !== false;

        const line: ReactElement = (
            <tr key={key} data-selected={chosen || undefined} className="group/row">
                {onSelect !== undefined && (
                    <td className="select-cell">
                        {selectable?.(row) !== false && (
                            <Tick
                                label={`Select ${name}`}
                                checked={chosen}
                                onChange={(next, extend) => choose(key, next, extend)}
                            />
                        )}
                    </td>
                )}
                {columns.map((column, index) => (
                    <td
                        key={column.key}
                        data-label={index === 0 || column.plain === true ? undefined : column.label}
                        className={classCell(column)}
                    >
                        {index === 0 ? column.render(row) : <div>{column.render(row)}</div>}
                    </td>
                ))}
                {menu !== undefined && (
                    <td>
                        {actionable && (
                            <Menu
                                trigger={<Button small tone="quiet" icon="more" aria-label={`Actions for ${name}`} />}
                            >
                                {items}
                            </Menu>
                        )}
                    </td>
                )}
            </tr>
        );

        return actionable ? <ContextMenu key={key} items={items}>{line}</ContextMenu> : line;
    }

    return (
        <div className="overflow-x-auto">
            <table aria-label={label} className="ledger">
                <thead>
                    <tr>
                        {onSelect !== undefined && (
                            <th scope="col" className="select-cell">
                                <Tick
                                    label="Select all"
                                    checked={count > 0 && count === keys.length}
                                    partial={count > 0 && count < keys.length}
                                    onChange={chooseAll}
                                />
                            </th>
                        )}
                        {columns.map(drawHeading)}
                        {menu !== undefined && <th scope="col"><span className="sr-only">Actions</span></th>}
                    </tr>
                </thead>
                {clusters.map(cluster => (
                    <tbody key={cluster.key}>
                        {group !== undefined && (
                            <tr className="group-row">
                                <th scope="rowgroup" colSpan={width}>
                                    {cluster.label}
                                    <span className="ml-2 font-normal text-ink-mute">{cluster.rows.length}</span>
                                </th>
                            </tr>
                        )}
                        {cluster.rows.map(drawRow)}
                    </tbody>
                ))}
            </table>
        </div>
    );
}
