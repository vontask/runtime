import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {useId, useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {auditsQuery, installationAuditsQuery, membersQuery, type AuditFilter, type Chain} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {describePath} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Choice, Field, Input, Select, type ChoiceOption} from "@/ui/field";
import {More} from "@/ui/ledger";
import {Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";

import {describeAudit, describeOutcome, type AuditRecord} from "./audit-text";
import {countCriteria, createFilter, NO_CRITERIA, type AuditPlace, type Criteria} from "./criteria";
import {ExportDialog} from "./export-dialog";
import {RecordDialog} from "./record-dialog";

type ActorKind = Schema<"ActorKind">;

const ACTORS: Readonly<Record<ActorKind, string>> = {
    user: "People",
    token: "API tokens",
    agent: "Machines",
    integration: "Integrations",
    plugin: "Plugins",
    system: "Runtime itself",
    unknown: "Unknown",
};

/** Marks beside a name. A person needs none. */
const ACTOR_NOTES: Readonly<Partial<Record<ActorKind, string>>> = {
    token: "API token",
    agent: "Machine",
    integration: "Integration",
    plugin: "Plugin",
    system: "Runtime",
};

const OUTCOMES: readonly ChoiceOption<Criteria["outcome"]>[] = [
    {value: "", label: "All"},
    {value: "succeeded", label: "Succeeded"},
    {value: "denied", label: "Refused"},
    {value: "failed", label: "Failed"},
];

interface ListProps {
    readonly chain: Chain;
    /** Keeps the list to one group, application, or instance. */
    readonly place?: AuditPlace | undefined;
}

/** The records of a workspace, or those of the installation when no chain is named. */
export function RecordList({chain, place}: ListProps): ReactElement {
    const [criteria, setFilterCriteria] = useState(NO_CRITERIA);
    const [shown, setRecordShown] = useState<AuditRecord>();
    const [exporting, setExportOpen] = useState(false);
    const filter: AuditFilter = {...createFilter(criteria), ...place};
    const local = useInfiniteQuery({...auditsQuery(chain ?? "", filter), enabled: chain !== undefined});
    const general = useInfiniteQuery({...installationAuditsQuery(filter), enabled: chain === undefined});
    const query = chain === undefined ? general : local;
    const records: readonly AuditRecord[] = query.data?.pages.flatMap(page => page.items) ?? [];
    const actions: readonly string[] = [...new Set(records.map(record => record.action))].sort();
    const {findEnvironment} = useWorkspace();

    const columns: readonly Column<AuditRecord>[] = [
        {
            key: "who",
            label: "Who",
            render: ({actor, owner}) => (
                <>
                    <span className="font-medium">{actor.name}</span>
                    <span className="ml-2 text-note text-ink-mute">
                        {ACTOR_NOTES[actor.kind]}
                        {owner !== undefined
                            && (actor.kind === "plugin" ? ` called by ${owner.name}` : ` of ${owner.name}`)}
                    </span>
                </>
            ),
        },
        {
            key: "action",
            label: "What happened",
            render: record => <ActionCell record={record} onOpen={() => setRecordShown(record)} />,
        },
        ...(chain === undefined ? [] : [{
            key: "place",
            label: "Where",
            render: ({scopeId, environmentId}: AuditRecord) => scopeId !== undefined && (
                <>
                    <ScopeLink scopeId={scopeId} environmentId={environmentId} />
                    {environmentId !== undefined && (
                        <span className="text-ink-mute"> in {findEnvironment(environmentId)?.name}</span>
                    )}
                </>
            ),
        }]),
        {key: "time", label: "When", render: ({at}) => <Moment at={at} />},
    ];

    return (
        <>
            <FilterBar
                chain={chain}
                place={place}
                criteria={criteria}
                actions={actions}
                onChange={setFilterCriteria}
                onExport={() => setExportOpen(true)}
            />
            {query.error !== null && <Failure error={query.error} subject="activity" retry={query.refetch} />}
            {query.isPending && <Pending rows={8} />}
            {query.isSuccess && records.length === 0 && (
                <p className="py-2 text-ink-mute">
                    {countCriteria(criteria) > 0 ? "Nothing matches these filters." : "Nothing has been recorded yet."}
                </p>
            )}
            {records.length > 0 && (
                <DataTable
                    label="Activity"
                    rows={records}
                    columns={columns}
                    identify={record => record.id}
                    describe={record => `${describeAudit(record).title}, by ${record.actor.name}`}
                    menu={record => (
                        <>
                            <Item onSelect={() => setRecordShown(record)}>Show details</Item>
                            {record.resourceId !== undefined && (
                                <Item
                                    icon="search"
                                    onSelect={() => setFilterCriteria({
                                        ...NO_CRITERIA,
                                        resource: record.resourceId ?? "",
                                    })}
                                >
                                    Show only what happened to this
                                </Item>
                            )}
                        </>
                    )}
                />
            )}
            <More query={query} />
            {shown !== undefined && (
                <RecordDialog
                    record={shown}
                    onFilter={chosen => {
                        setFilterCriteria({...NO_CRITERIA, ...chosen});
                        setRecordShown(undefined);
                    }}
                    onClose={() => setRecordShown(undefined)}
                />
            )}
            {exporting && <ExportDialog chain={chain} filter={filter} onClose={() => setExportOpen(false)} />}
        </>
    );
}

function ActionCell({record, onOpen}: {readonly record: AuditRecord; readonly onOpen: () => void}): ReactElement {
    const {title, subject} = describeAudit(record);
    const result: string | undefined = describeOutcome(record);

    return (
        <>
            <button
                type="button"
                data-resource
                onClick={onOpen}
                className="text-left decoration-edge underline-offset-3 hover:underline pointer-coarse:min-h-6"
            >
                {title}
                {subject !== undefined && <span className="text-ink-soft"> {subject}</span>}
            </button>
            {result !== undefined && (
                <span
                    className={`block text-note ${record.outcome === "succeeded" ? "text-ink-mute" : "font-medium text-warn"}`}
                >
                    {result}
                </span>
            )}
        </>
    );
}

interface BarProps extends ListProps {
    readonly criteria: Criteria;
    /** Actions among the loaded records, offered as suggestions. */
    readonly actions: readonly string[];
    readonly onChange: (criteria: Criteria) => void;
    readonly onExport: () => void;
}

function FilterBar({chain, place, criteria, actions, onChange, onExport}: BarProps): ReactElement {
    const [expanded, setFiltersExpanded] = useState(false);
    const {outcome, resource, request} = criteria;
    const count: number = countCriteria(criteria);
    const hidden: number = count - [outcome, resource, request].filter(value => value !== "").length;

    return (
        <div className="mb-2 grid gap-3">
            <div className="flex flex-wrap items-center gap-2">
                <Choice
                    label="Outcome"
                    value={outcome}
                    options={OUTCOMES}
                    onChange={value => onChange({...criteria, outcome: value})}
                />
                <Button
                    icon={expanded ? "down" : "right"}
                    aria-expanded={expanded}
                    onClick={() => setFiltersExpanded(!expanded)}
                >
                    {hidden === 0 ? "Filters" : `Filters (${hidden})`}
                </Button>
                {count > 0 && <Button tone="quiet" onClick={() => onChange(NO_CRITERIA)}>Clear filters</Button>}
                <Button className="ml-auto" onClick={onExport}>Export</Button>
            </div>
            {expanded && (
                <FilterFields chain={chain} place={place} criteria={criteria} actions={actions} onChange={onChange} />
            )}
            {(resource !== "" || request !== "") && (
                <p className="flex flex-wrap items-center gap-x-3 text-ink-soft">
                    {resource !== "" && <span>Only resource <code className="font-mono text-code break-all">{resource}</code></span>}
                    {request !== "" && <span>Only request <code className="font-mono text-code break-all">{request}</code></span>}
                </p>
            )}
        </div>
    );
}

type FieldsProps = Omit<BarProps, "onExport">;

function FilterFields({chain, place, criteria, actions, onChange}: FieldsProps): ReactElement {
    const {id, name, tree, environments, archived, can, holds} = useWorkspace();
    const {person, actor, scope, environment, first, last} = criteria;
    const placed: boolean = chain !== undefined;

    const places: readonly ScopeNode[] = [...tree.nodes.values()]
        .filter(({scope: place, parent}) => parent !== undefined && can("audit.read", {scopeId: place.id}));

    const members = useQuery({...membersQuery(id), enabled: placed && holds("access.manage")});

    return (
        <div className="grid gap-4 border-y border-rule py-4 sm:grid-cols-2 lg:grid-cols-4">
            {members.data !== undefined && (
                <Field label="Person" hint="Includes their tokens.">
                    {links => (
                        <Select
                            {...links}
                            value={person}
                            onChange={event => onChange({...criteria, person: event.target.value})}
                        >
                            <option value="">Everyone</option>
                            {members.data.map(member => (
                                <option key={member.userId} value={member.userId}>{member.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
            )}
            <Field label="Kind of actor">
                {links => (
                    <Select
                        {...links}
                        value={actor}
                        onChange={event => onChange({...criteria, actor: event.target.value as Criteria["actor"]})}
                    >
                        <option value="">Any</option>
                        {Object.entries(ACTORS).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
                    </Select>
                )}
            </Field>
            <ActionField
                key={criteria.action}
                value={criteria.action}
                actions={actions}
                onChange={action => onChange({...criteria, action})}
            />
            {placed && place === undefined && (
                <Field label="Group or application" hint="Includes everything inside it.">
                    {links => (
                        <Select
                            {...links}
                            value={scope}
                            onChange={event => onChange({...criteria, scope: event.target.value})}
                        >
                            <option value="">Anywhere</option>
                            {places.map(node => (
                                <option key={node.scope.id} value={node.scope.id}>
                                    {describePath(node, name)}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
            )}
            {placed && place?.instanceId === undefined && (
                <Field label="Environment">
                    {links => (
                        <Select
                            {...links}
                            value={environment}
                            onChange={event => onChange({...criteria, environment: event.target.value})}
                        >
                            <option value="">Any</option>
                            {[...environments, ...archived].map(item => (
                                <option key={item.id} value={item.id}>{item.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
            )}
            <Field label="From">
                {links => (
                    <Input
                        {...links}
                        type="date"
                        max={last === "" ? undefined : last}
                        value={first}
                        onChange={event => onChange({...criteria, first: event.target.value})}
                    />
                )}
            </Field>
            <Field label="Until" hint="Includes that day.">
                {links => (
                    <Input
                        {...links}
                        type="date"
                        min={first === "" ? undefined : first}
                        value={last}
                        onChange={event => onChange({...criteria, last: event.target.value})}
                    />
                )}
            </Field>
        </div>
    );
}

interface ActionProps {
    readonly value: string;
    readonly actions: readonly string[];
    readonly onChange: (action: string) => void;
}

/** The API matches whole action names, so searching while someone types would only show empty lists. */
function ActionField({value, actions, onChange}: ActionProps): ReactElement {
    const [text, setActionText] = useState(value);
    const list: string = useId();

    return (
        <Field label="Action" hint="A whole name, such as grant.created. Enter applies it.">
            {links => (
                <>
                    <Input
                        {...links}
                        code
                        list={list}
                        value={text}
                        onChange={event => {
                            const next: string = event.target.value;

                            setActionText(next);

                            if (next === "" || actions.includes(next)) {
                                onChange(next);
                            }
                        }}
                        onBlur={() => onChange(text.trim())}
                        onKeyDown={event => event.key === "Enter" && onChange(text.trim())}
                    />
                    <datalist id={list}>{actions.map(action => <option key={action} value={action} />)}</datalist>
                </>
            )}
        </Field>
    );
}
