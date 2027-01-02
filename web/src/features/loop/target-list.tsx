import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {loopTargetsQuery, targetsQuery, type LoopPlace} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Choice} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status, type StatusTone} from "@/ui/status";
import {SelectionBar} from "@/ui/toolbar";

import {useAddress} from "./address";
import {ScopeSelect} from "./list-filter";
import {LiveStatus} from "./live-status";
import type {LiveApplication} from "./live-text";
import {explainDiagnostic, MODES, STATES, type ChangeView, type LiveState, type LoopTarget} from "./loop-text";
import {ReleaseDialog} from "./release-dialog";

export function nameTarget({applicationId, environmentId}: Schema<"LoopTargetReference">): string {
    return `${applicationId}/${environmentId}`;
}

interface ListProps {
    readonly place: LoopPlace;
    readonly general?: boolean;
}

/** Every watched application and environment, with what waits there and how current its machines are. */
export function TargetList({place, general = false}: ListProps): ReactElement {
    const {id, slug, can, holds, findScope, findEnvironment} = useWorkspace();
    const navigate = useNavigate();
    const [{state, scope}, updateAddress] = useAddress();
    const [marked, setMarkedTargets] = useState<ReadonlySet<string>>(new Set());
    const [releasing, setReleaseTargets] = useState<readonly LoopTarget[]>();
    const suspended: boolean = state === "suspended";
    const query = useInfiniteQuery(loopTargetsQuery(id, {...place, ...(suspended ? {suspended} : {})}));
    const targets: readonly LoopTarget[] = query.data?.pages.flatMap(page => page.items) ?? [];

    // One request for all rows, and only where some revisions are applied live.
    const {data: places = []} = useQuery({
        ...targetsQuery(id),
        enabled: targets.some(({apply}) => apply === "live") && holds("instance.read"),
    });

    const applied = new Map(places.map(item => [nameTarget(item), item.live]));

    const choices: readonly LoopTarget[] = targets.filter(target => target.suspension !== undefined
        && can("config.publish", {scopeId: target.applicationId, environmentId: target.environmentId}));

    const chosen: readonly LoopTarget[] = choices.filter(target => marked.has(nameTarget(target)));

    const columns: readonly Column<LoopTarget>[] = [
        {
            key: "application",
            label: "Application",
            render: ({applicationId, environmentId}) => (
                <>
                    <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                    <span className="block text-note text-ink-mute">{findEnvironment(environmentId)?.name}</span>
                </>
            ),
        },
        {
            key: "mode",
            label: "When a file is edited",
            render: target => <ModeCell target={target} live={applied.get(nameTarget(target))} />,
        },
        {
            key: "counts",
            label: "Undecided edits",
            render: target => (
                <>
                    <StateCounts target={target} />
                    {target.latestAt !== undefined && (
                        <span className="block text-note text-ink-mute">Latest <Moment at={target.latestAt} /></span>
                    )}
                </>
            ),
        },
        {
            key: "machines",
            label: "Machines",
            render: target => (
                <>
                    <Freshness target={target} />
                    {target.diagnostics.length > 0 && <DiagnosticList diagnostics={target.diagnostics} />}
                </>
            ),
        },
    ];

    function describeTarget({applicationId, environmentId}: LoopTarget): string {
        const application: string = findScope(applicationId)?.scope.name ?? "an application";

        return `${application} in ${findEnvironment(environmentId)?.name ?? "an environment"}`;
    }

    return (
        <>
            <div className="mb-3 flex flex-wrap items-center gap-2">
                {(general || place.scopeId === undefined) && (
                    <Choice
                        label="Applications to show"
                        value={suspended ? "suspended" : "all"}
                        options={[{value: "all", label: "All"}, {value: "suspended", label: "Paused"}]}
                        onChange={value => updateAddress({state: value === "all" ? undefined : value})}
                    />
                )}
                {general && <ScopeSelect value={scope} onChange={value => updateAddress({scope: value})} />}
            </div>
            <SelectionBar count={chosen.length} noun="paused application" onClear={() => setMarkedTargets(new Set())}>
                <Button small icon="start" onClick={() => setReleaseTargets(chosen)}>Resume</Button>
            </SelectionBar>
            {query.error !== null && (
                <Failure error={query.error} subject="the watched applications" retry={query.refetch} />
            )}
            {query.isPending && <Pending rows={5} />}
            {query.isSuccess && targets.length === 0 && (
                <p className="py-2 text-ink-mute">
                    {suspended
                        ? "Live changes are not paused anywhere here."
                        : "No live change policy covers an application here."}
                </p>
            )}
            {targets.length > 0 && (
                <DataTable
                    label="Watched applications"
                    rows={targets}
                    columns={columns}
                    identify={nameTarget}
                    describe={describeTarget}
                    {...(choices.length > 1 ? {selected: marked, onSelect: setMarkedTargets} : {})}
                    menu={target => (
                        <>
                            <Item
                                onSelect={() => void navigate({
                                    to: "/$workspace/loop",
                                    params: {workspace: slug},
                                    search: previous => ({
                                        env: findEnvironment(target.environmentId)?.slug ?? previous.env,
                                        scope: target.applicationId,
                                        state: "all",
                                    }),
                                })}
                            >
                                See its edits
                            </Item>
                            {choices.includes(target) && (
                                <Item icon="start" onSelect={() => setReleaseTargets([target])}>
                                    Resume live changes
                                </Item>
                            )}
                        </>
                    )}
                />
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

interface ModeProps {
    readonly target: LoopTarget;
    readonly live: LiveApplication | undefined;
}

function ModeCell({target, live}: ModeProps): ReactElement {
    const {applicationId, environmentId, mode, apply, suspension} = target;

    if (suspension !== undefined) {
        return (
            <>
                <Status tone="failed">Paused <Moment at={suspension.since} /></Status>
                <span className="block max-w-sm text-note text-ink-soft">{suspension.message}</span>
            </>
        );
    }

    return (
        <>
            <span>{MODES[mode].label}</span>
            {live !== undefined && (
                <LiveStatus live={live} applicationId={applicationId} environmentId={environmentId} />
            )}
            {live === undefined && apply === "live" && (
                <span className="block text-note text-ink-mute">Applies revisions without a restart</span>
            )}
        </>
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
                    className="inline-flex min-h-6 items-center decoration-edge underline-offset-3 hover:underline"
                >
                    <Status tone={STATES[state].tone}>
                        {counts[state]} {state === "conflict" ? "in conflict" : STATES[state].label.toLowerCase()}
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
        return <span className="text-ink-mute">No instance runs yet</span>;
    }

    if (current === total) {
        return <span>{total < 3 ? ["Up to date", "Both up to date"][total - 1] : `All ${total} up to date`}</span>;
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

/** Machines may report many problems at once, so a row shows a few until somebody asks for all of them. */
export function DiagnosticList({diagnostics}: DiagnosticProps): ReactElement {
    const [expanded, setListExpanded] = useState(false);
    const shown = expanded ? diagnostics : diagnostics.slice(0, 1);

    return (
        <ul className="mt-1 max-w-sm text-note text-ink-soft">
            {shown.map((diagnostic, index) => (
                <li key={index} className="mb-0.5">
                    {explainDiagnostic(diagnostic)}
                    {diagnostic.path !== undefined && (
                        <span className="block break-all text-ink-mute">{diagnostic.path}</span>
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
