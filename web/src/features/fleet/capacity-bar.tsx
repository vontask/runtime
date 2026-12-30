import type {ReactElement} from "react";

const UNITS: readonly (readonly [number, string])[] = [[1024 ** 4, "TiB"], [1024 ** 3, "GiB"], [1024 ** 2, "MiB"]];

export function formatMemory(bytes: number): string {
    const [size, unit] = UNITS.find(([threshold]) => bytes >= threshold) ?? [1024 ** 2, "MiB"];

    return `${Number((bytes / size).toFixed(1))} ${unit}`;
}

export function formatCores(millis: number): string {
    const cores: number = Number((millis / 1000).toFixed(2));

    return `${cores} ${cores === 1 ? "core" : "cores"}`;
}

interface BarProps {
    readonly label: string;
    readonly total: number | undefined;
    readonly reserved: number | undefined;
    readonly format: (value: number) => string;
}

/** Reserved against total. Reservations are promises made by placement, not measured use. */
export function CapacityBar({label, total, reserved = 0, format}: BarProps): ReactElement {
    if (total === undefined || total === 0) {
        return <span className="text-ink-mute">Not reported</span>;
    }

    const share: number = Math.min(100, (reserved / total) * 100);

    return (
        <span className="inline-grid w-44 max-w-full gap-1 align-middle">
            <span
                role="meter"
                aria-label={`${label} reserved`}
                aria-valuemin={0}
                aria-valuemax={total}
                aria-valuenow={Math.min(reserved, total)}
                aria-valuetext={`${format(reserved)} of ${format(total)}`}
                className="block h-1.5 bg-rule"
            >
                <span
                    className={`block h-full ${share >= 90 ? "bg-warn-fill" : "bg-ink-soft"}`}
                    style={{width: `${share}%`}}
                />
            </span>
            <span className="text-note text-ink-soft">{format(reserved)} of {format(total)}</span>
        </span>
    );
}
