import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {loopTargetsQuery, type LoopPlace} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {Checkbox, Choice} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status, type StatusTone} from "@/ui/status";

import {useAddress} from "./address";
import {ScopeSelect} from "./list-filter";
import {explainDiagnostic, MODES, STATES, type ChangeView, type LiveState, type LoopTarget} from "./loop-text";
import {ReleaseDialog} from "./release-dialog";

export function nameTarget({applicationId, environmentId}: Schema<"LoopTargetReference">): string {
    return `${applicationId}/${environmentId}`;
}

interface ListProps {
    readonly place: LoopPlace;
    readonly general?: boolean;
}

/** Every application and environment that Loop watches, with what waits there and how current its agents are. */
export function TargetList({place, general = false}: ListProps): ReactElement {
    const {id, can} = useWorkspace();
    const [{state, scope}, updateAddress] = useAddress();
    const [marked, setMarkedTargets] = useState<ReadonlySet<string>>(new Set());
    const [releasing, setReleaseTargets] = useState<readonly LoopTarget[]>();
    const suspended: boolean = state === "suspended";
    const query = useInfiniteQuery(loopTargetsQuery(id, {...place, ...(suspended ? {suspended} : {})}));
    const targets: readonly LoopTarget[] = query.data?.pages.flatMap(page => page.items) ?? [];

    const choices: readonly LoopTarget[] = targets.filter(target => target.suspension !== undefined
        && can("config.publish", {scopeId: target.applicationId, environmentId: target.environmentId}));

    const chosen: readonly LoopTarget[] = choices.filter(target => marked.has(nameTarget(target)));

    function mark(name: string, checked: boolean): void {
        const next = new Set(marked);

        if (checked) {
            next.add(name);
        } else {
            next.delete(name);
        }

        setMarkedTargets(next);
    }

    return (
        <>
            <div className="mb-3 flex flex-wrap items-center gap-2">
                <Choice
                    label="Applications to show"
                    value={suspended ? "suspended" : "all"}
                    options={[{value: "all", label: "All"}, {value: "suspended", label: "Suspended"}]}
                    onChange={value => updateAddress({state: value === "all" ? undefined : value})}
                />
                {general && (
                    <div className="w-full sm:w-60">
                        <ScopeSelect value={scope} onChange={value => updateAddress({scope: value})} />
                    </div>
                )}
                {choices.length > 1 && (
                    <>
                        <span role="status" className="text-ink-soft">
                            {chosen.length > 0 ? `${countNoun(chosen.length, "application")} chosen` : ""}
                        </span>
                        {chosen.length > 0 && (
                            <Button small icon="start" onClick={() => setReleaseTargets(chosen)}>End suspension</Button>
                        )}
                        {chosen.length < choices.length && (
                            <Button
                                small
                                tone="quiet"
                                onClick={() => setMarkedTargets(new Set(choices.map(nameTarget)))}
                            >
                                Choose all {choices.length} suspended
                            </Button>
                        )}
                    </>
                )}
            </div>
            {query.error !== null && (
                <Failure error={query.error} subject="the applications that Loop watches" retry={query.refetch} />
            )}
            {query.isPending && <Pending rows={5} />}
            {query.isSuccess && targets.length === 0 && (
                <p className="py-2 text-ink-mute">
                    {suspended ? "Loop is not suspended anywhere here." : "Loop watches no application here."}
                </p>
            )}
            {targets.length > 0 && (
                <Ledger
                    label="Applications that Loop watches"
                    columns={["Application", "When a file changes", "Undecided changes", "Agents", ""]}
                >
                    {targets.map(target => (
                        <TargetRow
                            key={nameTarget(target)}
                            target={target}
                            selectable={choices.length > 1 && choices.includes(target)}
                            marked={marked.has(nameTarget(target))}
                            onMark={checked => mark(nameTarget(target), checked)}
                            onRelease={choices.includes(target) ? () => setReleaseTargets([target]) : undefined}
                        />
                    ))}
                </Ledger>
            )}
            <More query={query} label="Load more" />
            {releasing !== undefined && (
                <ReleaseDialog
                    targets={releasing}
                    onDone={() => setMarkedTargets(new Set())}
                    onClose={() => setReleaseTargets(undefined)}
                />
            )}
        </>
    );
}

interface RowProps {
    readonly target: LoopTarget;
    readonly selectable: boolean;
    readonly marked: boolean;
    readonly onMark: (checked: boolean) => void;
    /** Undefined where nothing is suspended, or where the reader may not end it. */
    readonly onRelease: (() => void) | undefined;
}

function TargetRow({target, selectable, marked, onMark, onRelease}: RowProps): ReactElement {
    const {findScope, findEnvironment} = useWorkspace();
    const {applicationId, environmentId, mode, apply, suspension, latestAt, diagnostics} = target;
    const environment: string | undefined = findEnvironment(environmentId)?.name;
    const application: string = findScope(applicationId)?.scope.name ?? "an application";
    const name: string = `${application} in ${environment ?? "an environment"}`;

    return (
        <tr>
            <Cell>
                <span className="flex items-start">
                    {selectable && (
                        <Checkbox label={<span className="sr-only">{name}</span>} checked={marked} onChange={onMark} />
                    )}
                    <span className="mt-0.5">
                        <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                        <span className="block text-note text-ink-mute">{environment}</span>
                    </span>
                </span>
            </Cell>
            <Cell label="When a file changes">
                {suspension === undefined
                    ? (
                        <>
                            <span>{MODES[mode].label}</span>
                            {apply === "live" && (
                                <span className="block text-note text-ink-mute">Applies revisions without a restart</span>
                            )}
                        </>
                    )
                    : (
                        <>
                            <Status tone="failed">Suspended</Status>
                            <span className="block max-w-sm text-note text-ink-soft">
                                {suspension.message} <Moment at={suspension.since} />
                            </span>
                        </>
                    )}
            </Cell>
            <Cell label="Undecided changes">
                <StateCounts target={target} />
                {latestAt !== undefined && (
                    <span className="block text-note text-ink-mute">Latest <Moment at={latestAt} /></span>
                )}
            </Cell>
            <Cell label="Agents">
                <Freshness target={target} />
                {diagnostics.length > 0 && <DiagnosticList diagnostics={diagnostics} />}
            </Cell>
            <Cell>
                {onRelease !== undefined && (
                    <Button small aria-label={`End the suspension of ${name}`} onClick={onRelease}>
                        End suspension
                    </Button>
                )}
            </Cell>
        </tr>
    );
}

/** The list that holds changes in a state, so that every count leads to exactly what it counts. */
const COUNTED: readonly {readonly state: LiveState; readonly view: ChangeView}[] = [
    {state: "conflict", view: "decide"},
    {state: "held", view: "decide"},
    {state: "withheld", view: "decide"},
    {state: "suppressed", view: "decide"},
    {state: "proposed", view: "moving"},
    {state: "pending", view: "moving"},
    {state: "observed", view: "recorded"},
];

export function StateCounts({target}: {readonly target: LoopTarget}): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {applicationId, environmentId, counts} = target;
    const present = COUNTED.filter(({state}) => (counts[state] ?? 0) > 0);

    if (present.length === 0) {
        return <span className="text-ink-mute">None</span>;
    }

    return (
        <span className="flex flex-wrap gap-x-4">
            {present.map(({state, view}) => (
                <Link
                    key={state}
                    to="/$workspace/loop"
                    params={{workspace: slug}}
                    search={previous => ({
                        env: findEnvironment(environmentId)?.slug ?? previous.env,
                        scope: applicationId,
                        ...(view === "decide" ? {} : {state: view}),
                    })}
                    className="decoration-edge underline-offset-3 hover:underline"
                >
                    <Status tone={STATES[state].tone}>
                        {counts[state]} {STATES[state].label.toLowerCase()}
                    </Status>
                </Link>
            ))}
        </span>
    );
}

export function Freshness({target: {agents}}: {readonly target: LoopTarget}): ReactElement {
    const {current, stale, missing} = agents;
    const total: number = current + stale + missing;

    if (total === 0) {
        return <span className="text-ink-mute">No instance is placed yet</span>;
    }

    if (current === total) {
        return <span>{total === 1 ? "Up to date" : `All ${total} up to date`}</span>;
    }

    const parts: readonly (readonly [string, StatusTone])[] = [
        ...(stale > 0 ? [[`${stale} with an outdated policy`, "warning"] as const] : []),
        ...(missing > 0 ? [[`${missing} never reported`, "unknown"] as const] : []),
        ...(current > 0 ? [[`${current} up to date`, "settled"] as const] : []),
    ];

    return (
        <span className="flex flex-wrap gap-x-4">
            {parts.map(([label, tone]) => <Status key={label} tone={tone}>{label}</Status>)}
        </span>
    );
}

interface DiagnosticProps {
    readonly diagnostics: readonly Schema<"LoopDiagnostic">[];
}

/** Agents may report many problems at once, so a row shows a few until somebody asks for all of them. */
export function DiagnosticList({diagnostics}: DiagnosticProps): ReactElement {
    const [expanded, setListExpanded] = useState(false);
    const shown = expanded ? diagnostics : diagnostics.slice(0, 1);

    return (
        <ul className="mt-1 max-w-sm text-note text-ink-soft">
            {shown.map((diagnostic, index) => (
                <li key={index} className="mb-0.5">
                    {explainDiagnostic(diagnostic)}
                    {diagnostic.path !== undefined && (
                        <span className="block font-mono break-all text-ink-mute">{diagnostic.path}</span>
                    )}
                </li>
            ))}
            {diagnostics.length > 1 && (
                <li>
                    <button
                        type="button"
                        aria-expanded={expanded}
                        onClick={() => setListExpanded(!expanded)}
                        className="min-h-6 underline decoration-edge underline-offset-3 hover:text-ink"
                    >
                        {expanded ? "Show fewer" : `Show ${countNoun(diagnostics.length - 1, "more message")}`}
                    </button>
                </li>
            )}
        </ul>
    );
}
