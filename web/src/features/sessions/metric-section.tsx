import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {metricsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure} from "@/ui/notice";
import {Section} from "@/ui/page";

type Metric = Schema<"InstanceMetric">;

const PROBLEMS: Readonly<Record<string, string>> = {
    unsupported: "Its provider cannot reach the ports of the instance.",
    not_running: "The application is not running.",
    unreachable: "The application does not accept connections on the port.",
    timeout: "The application did not answer in time.",
    status: "The application did not answer with status 200.",
    too_large: "The application published more than the agent reads.",
    malformed: "The application's answer is not valid Prometheus text.",
    absent: "The application does not publish it.",
    ambiguous: "Several series match, and the metric does not add them.",
    out_of_range: "The value is not a usable number.",
};

const COLUMNS: readonly string[] = ["Name", "Value", "Last six hours", "Measured"];

const FORMAT: Intl.NumberFormat = new Intl.NumberFormat("en-AU", {maximumSignificantDigits: 6});

/** The numbers that the application publishes about itself. A release that declares none has no such section. */
export function MetricSection({instance}: {readonly instance: Schema<"Instance">}): ReactElement | null {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(metricsQuery(id, instance.id));

    if (error !== null && data === undefined) {
        return (
            <Section title="Application metrics">
                <Failure error={error} subject="what the application reports" retry={refetch} />
            </Section>
        );
    }

    if (data === undefined || data.items.length === 0) {
        return null;
    }

    return (
        <Section title="Application metrics" note="Numbers that the application publishes about itself.">
            <Ledger label="Application metrics" columns={COLUMNS}>
                {data.items.map(metric => (
                    <tr key={metric.name}>
                        <Cell><span className="font-medium break-all">{metric.name}</span></Cell>
                        <Cell label="Value"><Reading metric={metric} /></Cell>
                        <Cell label="Last six hours"><Spread metric={metric} /></Cell>
                        <Cell label="Measured"><Freshness metric={metric} /></Cell>
                    </tr>
                ))}
            </Ledger>
        </Section>
    );
}

function Reading({metric: {value, ratePerSecond, unit, state}}: {readonly metric: Metric}): ReactElement {
    if (value === undefined) {
        return <span className="text-ink-mute">Unknown</span>;
    }

    return (
        <span className={state === "fresh" ? "tabular-nums" : "text-ink-mute tabular-nums"}>
            {FORMAT.format(value)}{unit !== "" && ` ${unit}`}
            {ratePerSecond !== undefined && <span className="block text-ink-soft">{FORMAT.format(ratePerSecond)} per second</span>}
        </span>
    );
}

/** The range of a gauge, or of a counter's increase, because the total itself only rises. */
function Spread({metric: {kind, points = []}}: {readonly metric: Metric}): ReactElement {
    const values: readonly number[] = points
        .map(({value, ratePerSecond}) => kind === "counter" ? ratePerSecond : value)
        .filter(value => value !== undefined);

    if (values.length === 0) {
        return <span className="text-ink-mute">No values</span>;
    }

    const lowest: string = FORMAT.format(Math.min(...values));
    const highest: string = FORMAT.format(Math.max(...values));

    return (
        <span className="tabular-nums">
            {lowest === highest ? lowest : `${lowest} to ${highest}`}{kind === "counter" && " per second"}
        </span>
    );
}

function Freshness({metric: {measuredAt, state, problem}}: {readonly metric: Metric}): ReactElement {
    return (
        <span className="grid gap-0.5">
            {measuredAt === undefined
                ? <span className="text-ink-mute">Never</span>
                : <span>{state === "stale" && "Out of date, "}<Moment at={measuredAt} /></span>}
            {problem !== undefined && (
                <span className="text-note text-ink-soft">{PROBLEMS[problem] ?? "The last attempt failed."}</span>
            )}
        </span>
    );
}
