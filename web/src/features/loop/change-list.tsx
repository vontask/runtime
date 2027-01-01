import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {liveChangesQuery, type LoopPlace} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {Checkbox, Choice} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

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
    const {id, can} = useWorkspace();
    const [{state, search, scope}, updateAddress] = useAddress();
    const [marked, setMarkedIds] = useState<ReadonlySet<string>>(new Set());
    const [decision, setBatchDecision] = useState<Decision>();
    const view: ChangeView = readView(state);
    const {states, empty: nothing} = CHANGE_VIEWS[view];
    const query = useInfiniteQuery(liveChangesQuery(id, {...place, path: search, state: states}));
    const groups: readonly ChangeGroup[] = groupChanges(query.data?.pages.flatMap(page => page.items) ?? []);
    const choices: readonly ChangeGroup[] = groups.filter(({change}) => listActions(change, can).length > 0);
    const chosen: readonly ChangeGroup[] = choices.filter(({change}) => marked.has(change.id));
    const limited: boolean = search !== undefined || (general && scope !== undefined);

    function mark(changeId: string, checked: boolean): void {
        const next = new Set(marked);

        if (checked) {
            next.add(changeId);
        } else {
            next.delete(changeId);
        }

        setMarkedIds(next);
    }

    return (
        <>
            <FilterBar general={general}>
                <Choice
                    label="Changes to show"
                    value={view}
                    options={VIEWS}
                    onChange={value => updateAddress({state: value === "decide" ? undefined : value})}
                />
            </FilterBar>
            {query.error !== null && <Failure error={query.error} subject="live changes" retry={query.refetch} />}
            {query.isPending && <Pending rows={6} />}
            {query.isSuccess && groups.length === 0 && (limited
                ? <p className="py-2 text-ink-mute">No change matches these filters.</p>
                : empty ?? <p className="py-2 text-ink-mute">{nothing}</p>)}
            {choices.length > 0 && (
                <SelectionBar
                    choices={choices}
                    chosen={chosen}
                    onChoose={items => setMarkedIds(new Set(items.map(({change}) => change.id)))}
                    onDecide={setBatchDecision}
                />
            )}
            {groups.length > 0 && (
                <Ledger
                    label="Live changes"
                    columns={["File", "State", ...(hidden.includes("application") ? [] : ["Application"]), "Changed"]}
                >
                    {groups.map(group => (
                        <ChangeRow
                            key={group.change.id}
                            group={group}
                            hidden={hidden}
                            selectable={choices.includes(group)}
                            marked={marked.has(group.change.id)}
                            onMark={checked => mark(group.change.id, checked)}
                        />
                    ))}
                </Ledger>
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

interface RowProps {
    readonly group: ChangeGroup;
    readonly hidden: readonly ListColumn[];
    readonly selectable: boolean;
    readonly marked: boolean;
    readonly onMark: (checked: boolean) => void;
}

function ChangeRow({group, hidden, selectable, marked, onMark}: RowProps): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {change} = group;
    const {id, path, state, dueAt, action, origin, latestAt, applicationId, environmentId} = change;
    const {label, tone} = STATES[state];

    return (
        <tr>
            <Cell>
                <span className="flex items-start">
                    {selectable && (
                        <Checkbox
                            label={<span className="sr-only">{path} on {change.instanceName}</span>}
                            checked={marked}
                            onChange={onMark}
                        />
                    )}
                    <span className="mt-0.5 min-w-0">
                        <Link
                            to="/$workspace/loop/changes/$changeId"
                            params={{workspace: slug, changeId: id}}
                            search={previous => ({env: previous.env})}
                            className="font-mono text-code font-semibold break-all decoration-edge underline-offset-3 hover:underline"
                        >
                            {path}
                        </Link>
                        <span className="block text-note text-ink-mute">
                            {describeForm(change)}
                            {!hidden.includes("instance") && <> on {nameInstances(group)}</>}
                        </span>
                    </span>
                </span>
            </Cell>
            <Cell label="State">
                <Status tone={tone}>{label}</Status>
                <span className="block max-w-md text-note text-ink-soft">{explainState(change)}</span>
                {dueAt !== undefined && state !== "restored" && (
                    <span className="block text-note text-ink-soft">
                        {action === "restore" ? "Replaced" : "Raises an alert"} <Moment at={dueAt} />
                    </span>
                )}
            </Cell>
            {!hidden.includes("application") && (
                <Cell label="Application">
                    <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                    <span className="block text-note text-ink-mute">{findEnvironment(environmentId)?.name}</span>
                </Cell>
            )}
            <Cell label="Changed">
                <Moment at={latestAt} />
                <span className="block text-note text-ink-mute">
                    {origin.kind === "session" ? `by ${origin.actor?.name ?? "somebody"}` : "directly on the machine"}
                </span>
            </Cell>
        </tr>
    );
}

interface BarProps {
    readonly choices: readonly ChangeGroup[];
    readonly chosen: readonly ChangeGroup[];
    readonly onChoose: (groups: readonly ChangeGroup[]) => void;
    readonly onDecide: (decision: Decision) => void;
}

function SelectionBar({choices, chosen, onChoose, onDecide}: BarProps): ReactElement {
    const {can} = useWorkspace();
    const selected: boolean = chosen.length > 0;
    const changes: readonly LiveChange[] = chosen.flatMap(({change, peers}) => [change, ...peers]);

    return (
        <div className="mb-1 flex min-h-9 flex-wrap items-center gap-2">
            <span role="status" className="text-ink-soft">
                {selected ? `${countNoun(chosen.length, "change")} chosen` : ""}
            </span>
            {selected && joinActions(changes, can).map(key => (
                <Button key={key} small icon={ACTIONS[key].icon} onClick={() => onDecide({changes, action: key})}>
                    {ACTIONS[key].label}
                </Button>
            ))}
            {choices.length > 1 && chosen.length < choices.length && (
                <Button small tone="quiet" onClick={() => onChoose(choices)}>
                    Choose all {choices.length} listed
                </Button>
            )}
            {selected && <Button small tone="quiet" onClick={() => onChoose([])}>Clear</Button>}
        </div>
    );
}
