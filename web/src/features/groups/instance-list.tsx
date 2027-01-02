import {useQuery} from "@tanstack/react-query";
import {Link, useNavigate, useSearch} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {provenanceQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {assessInstance, matchHealth, type HealthFilter} from "@/features/fleet/condition";
import {InstanceTable} from "@/features/fleet/instance-table";
import {useInstanceUsage} from "@/features/fleet/instance-usage";
import {Button, buttonClass} from "@/ui/button";
import type {Column, RowGroup} from "@/ui/data-table";
import {Dialog} from "@/ui/dialog";
import {Choice} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {useGroupInstances} from "./group-instances";

type Instance = Schema<"Instance">;
type Item = Schema<"GroupInstance">;

const HEALTH: readonly (readonly [HealthFilter, string])[] = [
    ["any", "All"],
    ["attention", "Needs attention"],
    ["running", "Running"],
    ["stopped", "Stopped"],
];

/** Every instance of a group, whether it lives there or is included, once each under its application. */
export function InstanceList({node}: {readonly node: ScopeNode}): ReactElement {
    const {slug, environment, findScope, findEnvironment} = useWorkspace();
    const {id: scopeId, name} = node.scope;
    const {search = "", state} = useSearch({strict: false});
    const [asked, setAskedInstance] = useState<Item>();
    const navigate = useNavigate();
    const {data, error, refetch, members, incomplete} = useGroupInstances(node);
    const usage = useInstanceUsage(environment?.id);
    const health: HealthFilter = HEALTH.find(([value]) => value === state)?.[0] ?? "any";
    const words: readonly string[] = search.toLowerCase().split(/\s+/).filter(word => word !== "");

    function change(key: "search" | "state", value: string): void {
        void navigate({
            to: ".",
            search: previous => ({...previous, [key]: value === "" ? undefined : value}),
            replace: true,
        });
    }

    /** The environment is part of the heading, which leaves more room for the columns. */
    function assignGroup({applicationId, environmentId}: Instance): RowGroup {
        const application: string = findScope(applicationId)?.scope.name ?? "An application you cannot see";
        const place: string = findEnvironment(environmentId)?.name ?? "a removed environment";

        return environment === undefined
            ? {key: `${applicationId}/${environmentId}`, label: `${application} in ${place}`}
            : {key: applicationId, label: application};
    }

    const located: readonly Instance[] | undefined = data?.filter(instance => {
        const text: string = [
            instance.name,
            findScope(instance.applicationId)?.scope.name,
            findEnvironment(instance.environmentId)?.name,
            assessInstance(instance).label,
        ].join(" ").toLowerCase();

        return words.every(word => text.includes(word));
    });

    const membership: Column<Instance> = {
        key: "membership",
        label: "Why it is here",
        render: instance => <Membership item={members.get(instance.id)} onAsk={setAskedInstance} />,
        sort: instance => members.get(instance.id)?.relation,
    };

    const monitoring: ReactElement = (
        <Link
            to="/$workspace/scopes/$scopeId/$view"
            params={{workspace: slug, scopeId, view: "monitoring"}}
            search={previous => ({env: previous.env})}
            className={buttonClass("plain", true)}
        >
            <Icon name="activity" />
            Monitoring
        </Link>
    );

    const clear: ReactElement = (
        <Button
            onClick={() => void navigate({to: ".", search: previous => ({env: previous.env}), replace: true})}
        >
            Clear filters
        </Button>
    );

    return (
        <>
            {(data?.length ?? 0) > 0 && (
                <Toolbar label="Filters" actions={monitoring}>
                    <SearchField
                        label="Search instances"
                        placeholder="Search instances"
                        value={search}
                        onChange={text => change("search", text)}
                    />
                    <Choice
                        label="State"
                        value={health}
                        options={HEALTH.map(([value, label]) => ({
                            value,
                            label: `${label} ${located?.filter(item => matchHealth(item, value)).length ?? 0}`,
                        }))}
                        onChange={value => change("state", value === "any" ? "" : value)}
                    />
                </Toolbar>
            )}
            {incomplete && (
                <div className="mb-3">
                    <Callout>{name} also holds instances that you cannot see. They are not listed or counted.</Callout>
                </div>
            )}
            <InstanceTable
                query={{data: located?.filter(instance => matchHealth(instance, health)), error, refetch}}
                hidden={["application", "environment"]}
                // The column that explains the membership needs the room. Monitoring has the measurements.
                usage={members.size === 0 ? usage : undefined}
                group={assignGroup}
                extra={members.size === 0 ? [] : [membership]}
                empty={data?.length === 0
                    ? (
                        <Empty title="No instances yet">
                            Instances appear here once an application of {name} has been deployed.
                        </Empty>
                    )
                    : <Empty title="No instances match" action={clear}>Change the search or the filters.</Empty>}
            />
            {asked !== undefined && (
                <ReasonDialog node={node} item={asked} onClose={() => setAskedInstance(undefined)} />
            )}
        </>
    );
}

interface MembershipProps {
    readonly item: Item | undefined;
    readonly onAsk: (item: Item) => void;
}

/** Whether an instance belongs to the group or is included. The button explains through what. */
function Membership({item, onAsk}: MembershipProps): ReactElement {
    if (item === undefined) {
        return <>Belongs here</>;
    }

    const relation: string = item.relation === "home" ? "Belongs here" : "Included";

    return (
        <span className="inline-flex flex-wrap items-center gap-x-3">
            <button
                type="button"
                aria-label={`${relation}. Explain why ${item.name} is here`}
                onClick={() => onAsk(item)}
                className="min-h-6 rounded-xs whitespace-nowrap underline decoration-edge decoration-dotted underline-offset-3 hover:decoration-ink"
            >
                {relation}
            </button>
            {item.waiting && <Status tone="waiting">Waits for approval</Status>}
        </span>
    );
}

interface ReasonProps {
    readonly node: ScopeNode;
    readonly item: Item;
    readonly onClose: () => void;
}

function explainReason({scope, home, included, matched}: Schema<"GroupReason">): string {
    const parts: readonly string[] = [
        home ? "is its application" : "",
        included ? `includes ${scope.kind === "application" ? "it" : "it or its application"}` : "",
        matched ? "has a rule that matches it" : "",
    ].filter(part => part !== "");

    return `${scope.name} ${new Intl.ListFormat("en-AU").format(parts)}`;
}

function ReasonDialog({node, item, onClose}: ReasonProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(provenanceQuery(id, node.scope.id, item.instanceId));

    return (
        <Dialog open title={`Why ${item.name} is in ${node.scope.name}`} onClose={onClose}>
            <div className="grid gap-4 overflow-y-auto px-5 pt-1 pb-5">
                {error !== null && <Failure error={error} subject="the reason" retry={refetch} />}
                {error === null && data === undefined && <Pending rows={2} />}
                {data !== undefined && (
                    <>
                        <div>
                            <h3 className="font-medium">Shortest way</h3>
                            <ol className="mt-1 flex flex-wrap items-center gap-1.5">
                                {data.path.map(scope => (
                                    <li key={scope.id} className="flex items-center gap-1.5">
                                        {scope.name}
                                        <Icon name="right" size={12} className="text-ink-mute" />
                                    </li>
                                ))}
                                <li className="font-semibold">{item.name}</li>
                            </ol>
                        </div>
                        <div>
                            <h3 className="font-medium">Everything that brings it here</h3>
                            <ul className="mt-1 border-t border-rule">
                                {data.reasons.map(reason => (
                                    <li key={reason.scope.id} className="border-b border-rule py-1.5">
                                        {explainReason(reason)}
                                    </li>
                                ))}
                            </ul>
                        </div>
                        {data.incomplete && (
                            <p className="text-ink-mute">Part of the way is hidden from you.</p>
                        )}
                    </>
                )}
            </div>
        </Dialog>
    );
}
