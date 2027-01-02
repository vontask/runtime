import {useInfiniteQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {liveChangesQuery, type LoopPlace} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Select} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Divider, Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";
import {SelectionBar} from "@/ui/toolbar";

import {useAddress} from "./address";
import {DecisionDialog} from "./decision-dialog";
import {FilterBar} from "./list-filter";
import {
    ACTIONS,
    groupChanges,
    joinActions,
    listActions,
    nameInstances,
    type ChangeGroup,
    type LoopAction,
} from "./loop-actions";
import {
    assessState,
    CHANGE_VIEWS,
    describeForm,
    explainState,
    readView,
    STATES,
    type ChangeView,
    type LiveChange,
} from "./loop-text";

const VIEWS = (Object.keys(CHANGE_VIEWS) as ChangeView[]).map(value => ({value, label: CHANGE_VIEWS[value].label}));

/** Kept apart from the selection, whose rows leave the list as soon as they have been decided. */
interface Decision {
    readonly changes: readonly LiveChange[];
    readonly action: LoopAction;
}

type ListColumn = "application" | "instance";

interface ListProps {
    readonly place: LoopPlace;
    readonly hidden?: readonly ListColumn[];
    /** Offers a filter by group and application. */
    readonly general?: boolean;
    /** Replaces the text for a list without any change, where the page knows a better one. */
    readonly empty?: ReactNode;
}

/** Live changes of a place, those that need a person first. */
export function ChangeList({place, hidden = [], general = false, empty}: ListProps): ReactElement {
    const {id, slug, can, findEnvironment} = useWorkspace();
    const navigate = useNavigate();
    const [{state, search, scope}, updateAddress] = useAddress();
    const [marked, setMarkedIds] = useState<ReadonlySet<string>>(new Set());
    const [decision, setBatchDecision] = useState<Decision>();
    const view: ChangeView = readView(state);
    const {states, empty: nothing} = CHANGE_VIEWS[view];
    const query = useInfiniteQuery(liveChangesQuery(id, {...place, path: search, state: states}));
    const groups: readonly ChangeGroup[] = groupChanges(query.data?.pages.flatMap(page => page.items) ?? []);
    const selectable: boolean = groups.some(({change}) => listActions(change, can).length > 0);
    const chosen: readonly ChangeGroup[] = groups.filter(({change}) => marked.has(change.id));
    const limited: boolean = search !== undefined || (general && scope !== undefined);

    const columns: readonly Column<ChangeGroup>[] = [
        {
            key: "file",
            label: "File",
            render: group => (
                <>
                    <Link
                        data-resource
                        to="/$workspace/loop/changes/$changeId"
                        params={{workspace: slug, changeId: group.change.id}}
                        search={previous => ({env: previous.env})}
                        className="font-medium break-all decoration-edge underline-offset-3 hover:underline"
                    >
                        {group.change.path}
                    </Link>
                    <span className="block text-note text-ink-mute">
                        {describeForm(group.change)}
                        {!hidden.includes("instance") && <> on {nameInstances(group)}</>}
                    </span>
                </>
            ),
        },
        {key: "state", label: "State", render: ({change}) => <ChangeState change={change} />},
        ...(hidden.includes("application") ? [] : [{
            key: "application",
            label: "Application",
            render: ({change: {applicationId, environmentId}}: ChangeGroup) => (
                <>
                    <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                    <span className="block text-note text-ink-mute">{findEnvironment(environmentId)?.name}</span>
                </>
            ),
        }]),
        {
            key: "changed",
            label: "Edited",
            render: ({change: {latestAt, origin}}) => (
                <>
                    <Moment at={latestAt} />
                    <span className="block text-note whitespace-nowrap text-ink-mute">
                        {origin.kind === "session"
                            ? `by ${origin.actor?.name ?? "someone"}`
                            : "on the machine"}
                    </span>
                </>
            ),
        },
    ];

    function decide(items: readonly ChangeGroup[], action: LoopAction): void {
        setBatchDecision({changes: items.flatMap(({change, peers}) => [change, ...peers]), action});
    }

    function drawMenu(group: ChangeGroup): ReactElement {
        const {change, peers} = group;
        const actions: readonly LoopAction[] = joinActions([change, ...peers], can);

        return (
            <>
                <Item
                    onSelect={() => void navigate({
                        to: "/$workspace/loop/changes/$changeId",
                        params: {workspace: slug, changeId: change.id},
                        search: previous => ({env: previous.env}),
                    })}
                >
                    See the difference
                </Item>
                {actions.length > 0 && <Divider />}
                {actions.map(key => (
                    <Item key={key} icon={ACTIONS[key].icon} onSelect={() => decide([group], key)}>
                        {ACTIONS[key].label}
                    </Item>
                ))}
            </>
        );
    }

    const shared: readonly LoopAction[] = joinActions(
        chosen.flatMap(({change, peers}) => [change, ...peers]),
        can,
    );

    return (
        <>
            <FilterBar general={general}>
                <Select
                    aria-label="Edits to show"
                    className="sm:max-w-48"
                    value={view}
                    onChange={event => updateAddress({
                        state: event.target.value === "decide" ? undefined : event.target.value,
                    })}
                >
                    {VIEWS.map(({value, label}) => <option key={value} value={value}>{label}</option>)}
                </Select>
            </FilterBar>
            <SelectionBar count={chosen.length} noun="edit" onClear={() => setMarkedIds(new Set())}>
                {shared.map(key => (
                    <Button key={key} small icon={ACTIONS[key].icon} onClick={() => decide(chosen, key)}>
                        {ACTIONS[key].label}
                    </Button>
                ))}
                {shared.length === 0 && <span>No action applies to all of them.</span>}
            </SelectionBar>
            {query.error !== null && <Failure error={query.error} subject="live changes" retry={query.refetch} />}
            {query.isPending && <Pending rows={6} />}
            {query.isSuccess && groups.length === 0 && (limited
                ? (
                    <p className="py-2 text-ink-mute">
                        No edit matches these filters.{" "}
                        <button
                            type="button"
                            className="text-ink underline decoration-edge underline-offset-3"
                            onClick={() => updateAddress({search: undefined, scope: undefined})}
                        >
                            Clear the filters
                        </button>
                    </p>
                )
                : empty ?? <p className="py-2 text-ink-mute">{nothing}</p>)}
            {groups.length > 0 && (
                <DataTable
                    label="Live changes"
                    rows={groups}
                    columns={columns}
                    identify={({change}) => change.id}
                    describe={({change}) => `${change.path} on ${change.instanceName}`}
                    menu={drawMenu}
                    {...(selectable ? {selected: marked, onSelect: setMarkedIds} : {})}
                />
            )}
            <More query={query} />
            {decision !== undefined && (
                <DecisionDialog
                    {...decision}
                    onDone={() => setMarkedIds(new Set())}
                    onClose={() => setBatchDecision(undefined)}
                />
            )}
        </>
    );
}

function ChangeState({change}: {readonly change: LiveChange}): ReactElement {
    const {state, dueAt, action} = change;
    const explanation: string = explainState(change);

    return (
        <>
            <Status tone={assessState(change)}>{STATES[state].label}</Status>
            <span className="block max-w-80 truncate text-note text-ink-soft" title={explanation}>{explanation}</span>
            {dueAt !== undefined && state !== "restored" && (
                <span className="block text-note text-ink-soft">
                    {action === "restore" ? "Undone" : "Raises an alert"} <Moment at={dueAt} />
                </span>
            )}
        </>
    );
}
