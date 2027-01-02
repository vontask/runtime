import type {ReactElement} from "react";

import {Moment} from "@/ui/moment";

export interface ChartPoint {
    readonly at: string;
    readonly value?: number | undefined;
}

interface ResourceChartProps {
    readonly label: string;
    readonly points: readonly ChartPoint[];
    readonly format: (value: number) => string;
    readonly note?: string;
    /** The present value and its limit, shown beside the label. */
    readonly current?: ChartReading;
}

interface ChartReading {
    readonly value: number | undefined;
    readonly limit?: number | undefined;
    /** Stands for the limit where none is known or set. */
    readonly absent: string;
}

interface HeadingProps {
    readonly label: string;
    readonly current: ChartReading | undefined;
    readonly format: (value: number) => string;
}

/** Turns amber from nine tenths of the limit, where the machine is about to slow down or stop the instance. */
function ChartHeading({label, current, format}: HeadingProps): ReactElement {
    if (current === undefined) {
        return <figcaption className="font-medium">{label}</figcaption>;
    }

    const {value, limit, absent} = current;
    const tight: boolean = value !== undefined && limit !== undefined && value >= limit * 0.9;

    return (
        <figcaption className="flex flex-wrap items-baseline justify-between gap-x-3">
            <span className="font-medium">{label}</span>
            <span className="tabular-nums">
                {value === undefined
                    ? <span className="text-ink-mute">Not measured</span>
                    : <span className={`font-medium ${tight ? "text-warn" : ""}`}>{format(value)}</span>}
                <span className="text-ink-mute">{" "}{limit === undefined ? absent : `of ${format(limit)}`}</span>
            </span>
        </figcaption>
    );
}

const WIDTH = 640;
const HEIGHT = 120;
const LEFT = 4;
const RIGHT = 4;
const TOP = 6;
const BOTTOM = 1;

/** A line chart of known values with a textual summary and a numeric table. Unknown points are gaps, never zero. */
export function ResourceChart({label, points, format, note, current: reading}: ResourceChartProps): ReactElement {
    const known = points
        .map((point, index) => ({...point, index}))
        .filter((point): point is {readonly at: string; readonly value: number; readonly index: number} =>
            point.value !== undefined);

    if (known.length === 0) {
        return (
            <figure className="min-w-0">
                <ChartHeading label={label} current={reading} format={format} />
                <p className="mt-1 text-ink-mute">No known values in this range.</p>
                {note !== undefined && <p className="text-note text-ink-mute">{note}</p>}
                {points.length > 0 && (
                    <details className="mt-1 text-note text-ink-mute">
                        <summary>Show measurements</summary>
                        <p>{points.length} points, all unknown or not measured.</p>
                    </details>
                )}
            </figure>
        );
    }

    const values: readonly number[] = known.map(point => point.value);
    const lowest: number = Math.min(...values);
    const highest: number = Math.max(...values);
    const unknown: number = points.length - known.length;

    const x = (index: number): number => points.length === 1
        ? (LEFT + WIDTH - RIGHT) / 2
        : LEFT + ((WIDTH - LEFT - RIGHT) * index) / (points.length - 1);

    // The axis starts at zero, so that small changes of a large value do not look dramatic.
    const y = (value: number): number => TOP + (HEIGHT - TOP - BOTTOM) * (1 - value / (highest > 0 ? highest : 1));

    const segments: {readonly index: number; readonly value: number}[][] = [];

    let current: {readonly index: number; readonly value: number}[] = [];

    points.forEach((point, index) => {
        if (point.value === undefined) {
            if (current.length > 0) {
                segments.push(current);
                current = [];
            }
        } else {
            current.push({index, value: point.value});
        }
    });

    if (current.length > 0) {
        segments.push(current);
    }

    return (
        <figure className="min-w-0">
            <ChartHeading label={label} current={reading} format={format} />
            <svg
                viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
                preserveAspectRatio="none"
                role="img"
                aria-label={`${label}: ${known.length} known points from ${format(lowest)} to ${format(highest)}`}
                className="mt-1.5 block h-24 w-full border-b border-line bg-sunk text-here"
            >
                {segments.map((segment, index) => <Trace key={index} segment={segment} x={x} y={y} />)}
            </svg>
            <div className="mt-1 flex justify-between gap-3 text-tiny text-ink-mute">
                <span>{points[0] !== undefined && <Moment at={points[0].at} />}</span>
                <span>
                    {lowest === highest ? format(highest) : `${format(lowest)} to ${format(highest)}`}
                    {unknown > 0 && `, ${unknown} not measured`}
                </span>
                <Moment at={points.at(-1)?.at ?? ""} />
            </div>
            {note !== undefined && <p className="text-note text-ink-mute">{note}</p>}
            <details className="mt-1 text-note text-ink-mute">
                <summary>Show numbers</summary>
                <table className="mt-1 w-full text-left">
                    <thead>
                        <tr><th scope="col">Measured</th><th scope="col">{label}</th></tr>
                    </thead>
                    <tbody>
                        {points.map((point, index) => (
                            <tr key={`${point.at}-${index}`}>
                                <td><Moment at={point.at} /></td>
                                <td>{point.value === undefined ? "Unknown" : format(point.value)}</td>
                            </tr>
                        ))}
                    </tbody>
                </table>
            </details>
        </figure>
    );
}

interface TraceProps {
    readonly segment: readonly {readonly index: number; readonly value: number}[];
    readonly x: (index: number) => number;
    readonly y: (value: number) => number;
}

/** One unbroken run of measurements. A single one has no length, and its round caps draw it as a dot. */
function Trace({segment, x, y}: TraceProps): ReactElement | null {
    const [first] = segment;
    const last = segment.at(-1);

    if (first === undefined || last === undefined) {
        return null;
    }

    const line: string = segment.map(point => `${x(point.index)},${y(point.value)}`).join(" ");

    return (
        <g>
            <polygon
                fill="currentColor"
                fillOpacity="0.1"
                points={`${x(first.index)},${HEIGHT} ${line} ${x(last.index)},${HEIGHT}`}
            />
            <path
                d={`M${line.replaceAll(" ", "L")}${segment.length === 1 ? "h0" : ""}`}
                fill="none"
                stroke="currentColor"
                strokeWidth={segment.length === 1 ? 4 : 1.5}
                strokeLinecap="round"
                strokeLinejoin="round"
                vectorEffect="non-scaling-stroke"
            />
        </g>
    );
}
