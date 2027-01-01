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
}

const WIDTH = 640;
const HEIGHT = 150;
const LEFT = 8;
const RIGHT = 8;
const TOP = 10;
const BOTTOM = 18;

/** A line chart of known values with a textual summary and a numeric table. Unknown points are gaps, never zero. */
export function ResourceChart({label, points, format, note}: ResourceChartProps): ReactElement {
    const known = points
        .map((point, index) => ({...point, index}))
        .filter((point): point is {readonly at: string; readonly value: number; readonly index: number} =>
            point.value !== undefined);

    if (known.length === 0) {
        return (
            <figure className="border-t border-edge pt-3">
                <figcaption className="font-medium">{label}</figcaption>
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
    const span: number = highest - lowest;
    const last = known.reduce((latest, point) => point.index >= latest.index ? point : latest);
    const unknown: number = points.length - known.length;

    const x = (index: number): number => points.length === 1
        ? (LEFT + WIDTH - RIGHT) / 2
        : LEFT + ((WIDTH - LEFT - RIGHT) * index) / (points.length - 1);

    const y = (value: number): number => span === 0
        ? TOP + (HEIGHT - TOP - BOTTOM) / 2
        : TOP + (HEIGHT - TOP - BOTTOM) * (1 - (value - lowest) / span);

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
        <figure className="border-t border-edge pt-3">
            <figcaption className="font-medium">{label}</figcaption>
            <p className="mt-0.5 text-note text-ink-soft">
                {known.length} measured {known.length === 1 ? "point" : "points"}; lowest {format(lowest)}, highest{" "}
                {format(highest)}; latest {format(last.value)} at <Moment at={last.at} />.
                {unknown > 0 && ` ${unknown} unknown ${unknown === 1 ? "point is" : "points are"} not drawn.`}
            </p>
            <svg
                viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
                role="img"
                aria-label={`${label}: ${known.length} known points from ${format(lowest)} to ${format(highest)}`}
                className="mt-2 block h-32 w-full text-ink-soft"
            >
                <line
                    x1={LEFT} x2={WIDTH - RIGHT} y1={TOP} y2={TOP}
                    stroke="currentColor" strokeOpacity="0.15" strokeDasharray="2 4"
                />
                <line
                    x1={LEFT} x2={WIDTH - RIGHT} y1={HEIGHT - BOTTOM} y2={HEIGHT - BOTTOM}
                    stroke="currentColor" strokeOpacity="0.15" strokeDasharray="2 4"
                />
                {segments.map((segment, index) => (
                    <g key={index}>
                        {segment.length > 1 && (
                            <polyline
                                fill="none"
                                stroke="currentColor"
                                strokeWidth="2"
                                points={segment.map(point => `${x(point.index)},${y(point.value)}`).join(" ")}
                            />
                        )}
                        {segment.map(point => (
                            <circle
                                key={point.index}
                                cx={x(point.index)}
                                cy={y(point.value)}
                                r="2.5"
                                fill="currentColor"
                            />
                        ))}
                    </g>
                ))}
            </svg>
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
