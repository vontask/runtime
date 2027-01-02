import {useQuery} from "@tanstack/react-query";
import {Link, useNavigate, useSearch} from "@tanstack/react-router";
import {useMemo} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {agentsQuery, instancesQuery} from "@/api/queries";
import {usePreference} from "@/app/preference";
import {useWorkspace} from "@/app/workspace";
import {Button, buttonClass} from "@/ui/button";
import type {RowGroup} from "@/ui/data-table";
import {Choice} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Item, Menu} from "@/ui/menu";
import {Empty} from "@/ui/notice";
import {Page} from "@/ui/page";
import {Picker, type PickerOption} from "@/ui/picker";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {assessInstance, matchHealth, type HealthFilter} from "./condition";
import {mayCreate} from "./create-page";
import {InstanceTable} from "./instance-table";
import {useInstanceUsage} from "./instance-usage";

type Instance = Schema<"Instance">;

const HEALTH: readonly (readonly [HealthFilter, string])[] = [
    ["any", "All"],
    ["attention", "Needs attention"],
    ["running", "Running"],
    ["stopped", "Stopped"],
];

const GROUPS = [
    ["none", "No grouping"],
    ["home", "Group"],
    ["application", "Application"],
    ["environment", "Environment"],
    ["machine", "Machine"],
] as const;

type GroupKey = (typeof GROUPS)[number][0];

/** The value of a picker cannot be empty, and no scope has this identifier. */
const EVERYWHERE = "all";

export function InstancesPage(): ReactElement {
    const {id, slug, tree, environment, holds, findScope, findEnvironment} = useWorkspace();
    const {search = "", state, scope} = useSearch({strict: false});
    const [stored, storeGroup] = usePreference("instances.group");
    const navigate = useNavigate();
    const query = useQuery(instancesQuery(id, {environmentId: environment?.id}));
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const usage = useInstanceUsage(environment?.id);
    const machines = useMemo(() => new Map((agents.data ?? []).map(({id: key, name}) => [key, name])), [agents.data]);
    const health: HealthFilter = HEALTH.find(([value]) => value === state)?.[0] ?? "any";
    const grouping: GroupKey = GROUPS.find(([value]) => value === stored)?.[0] ?? "none";
    const words: readonly string[] = search.toLowerCase().split(/\s+/).filter(word => word !== "");
    const place: string = scope ?? EVERYWHERE;
    const filtered: boolean = words.length > 0 || health !== "any" || scope !== undefined;
    const data: readonly Instance[] | undefined = query.data;

    /** The identifiers of an application and every group around it. */
    function listAncestors(scopeId: string): readonly string[] {
        const parent: string | undefined = findScope(scopeId)?.scope.parentId;

        return parent === undefined ? [scopeId] : [scopeId, ...listAncestors(parent)];
    }

    function describe(instance: Instance): string {
        const {name, applicationId, environmentId, agentId, observed} = instance;

        return [
            name,
            ...listAncestors(applicationId).map(item => findScope(item)?.scope.name),
            findEnvironment(environmentId)?.name,
            machines.get(agentId ?? ""),
            assessInstance(instance).label,
            ...observed.ports.map(({host}) => host),
        ].join(" ").toLowerCase();
    }

    function change(key: "search" | "state" | "scope", value: string): void {
        void navigate({
            to: ".",
            search: previous => ({...previous, [key]: value === "" ? undefined : value}),
            replace: true,
        });
    }

    const located: readonly Instance[] | undefined = data?.filter(instance => {
        const text: string = words.length === 0 ? "" : describe(instance);

        return words.every(word => text.includes(word))
            && (scope === undefined || listAncestors(instance.applicationId).includes(scope));
    });

    const used: ReadonlySet<string> = new Set((data ?? []).flatMap(item => listAncestors(item.applicationId)));

    const scopes: readonly PickerOption[] = [
        {value: EVERYWHERE, label: "All applications"},
        ...[...tree.nodes.values()]
            .filter(node => used.has(node.scope.id) && node.scope.kind !== "root")
            .map(({scope: {id: value, name, kind, parentId = ""}}) => ({
                value,
                label: name,
                icon: kind === "application" ? "application" as const : "group" as const,
                note: findScope(parentId)?.scope.name ?? "",
            })),
    ];

    const chosen: string = scopes.find(({value}) => value === place)?.label ?? "All applications";

    function assignGroup({applicationId, environmentId, agentId = ""}: Instance): RowGroup {
        switch (grouping) {
            case "home": {
                const home = findScope(findScope(applicationId)?.scope.parentId ?? "")?.scope;

                return {key: home?.id ?? "", label: home?.name ?? "Other"};
            }
            case "environment":
                return {key: environmentId, label: findEnvironment(environmentId)?.name ?? "Removed environment"};
            case "machine":
                return {key: agentId, label: machines.get(agentId) ?? (agentId === "" ? "No machine yet" : "Machine")};
            case "application":
            case "none":
                return {key: applicationId, label: findScope(applicationId)?.scope.name ?? "Application"};
        }
    }

    /** Starts from the application that the list shows, when it shows one. */
    const add: ReactElement | false = mayCreate({holds}) && (
        <Link
            to="/$workspace/instances/new"
            params={{workspace: slug}}
            search={previous => ({env: previous.env, scope: previous.scope})}
            className={buttonClass("primary")}
        >
            <Icon name="add" />
            New instance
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
        <Page title="Instances" actions={(data?.length ?? 0) > 0 && add}>
            {(data?.length ?? 0) > 0 && (
                <Toolbar
                    label="Filters"
                    actions={(
                        <Menu
                            trigger={(
                                <Button small tone="quiet" icon="group">
                                    {grouping === "none"
                                        ? "Group by"
                                        : `By ${GROUPS.find(([key]) => key === grouping)?.[1].toLowerCase()}`}
                                </Button>
                            )}
                        >
                            {GROUPS.map(([key, label]) => (
                                <Item
                                    key={key}
                                    checked={key === grouping}
                                    onSelect={() => storeGroup(key === "none" ? undefined : key)}
                                >
                                    {label}
                                </Item>
                            ))}
                        </Menu>
                    )}
                >
                    <SearchField
                        label="Search instances"
                        placeholder="Search instances"
                        value={search}
                        onChange={text => change("search", text)}
                    />
                    <div className="w-48 max-w-full">
                        <Picker
                            aria-label={`Application or group: ${chosen}`}
                            value={place}
                            options={scopes}
                            onChange={value => change("scope", value === EVERYWHERE ? "" : value)}
                        />
                    </div>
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
            <InstanceTable
                query={{
                    data: located?.filter(instance => matchHealth(instance, health)),
                    error: query.error,
                    refetch: query.refetch,
                }}
                hidden={environment === undefined ? [] : ["environment"]}
                usage={usage}
                group={grouping === "none" ? undefined : assignGroup}
                empty={filtered && data?.length !== 0
                    ? <Empty title="No instances match" action={clear}>Change the search or the filters.</Empty>
                    : (
                        <Empty
                            title={environment === undefined
                                ? "No instances yet"
                                : `No instances in ${environment.name}`}
                            action={add}
                        >
                            An instance is one running copy of an application, such as a bot, a website, or a game
                            server.
                        </Empty>
                    )}
            />
        </Page>
    );
}
