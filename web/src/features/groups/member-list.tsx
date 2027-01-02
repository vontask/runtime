import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {groupMembersQuery, groupQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeDialogs, ScopeItems, type ScopeAction} from "@/features/scopes/scope-actions";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Icon} from "@/ui/icon";
import {More} from "@/ui/ledger";
import {Item} from "@/ui/menu";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

import {describeHome, describeRule} from "./group-text";
import {RuleDialog} from "./rule-dialog";

type Member = Schema<"GroupMember">;

/** What a group includes from elsewhere. Every row names the home, because the settings come from there. */
export function MemberList({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, name: root, can, findScope, findEnvironment} = useWorkspace();
    const {id: scopeId, name} = node.scope;
    const members = useInfiniteQuery(groupMembersQuery(id, scopeId, "included"));
    const [action, setAction] = useState<ScopeAction>();
    const editable: boolean = can("group.manage", {scopeId});

    if (members.error !== null) {
        return <Failure error={members.error} subject={`what ${name} includes`} retry={members.refetch} />;
    }

    if (members.data === undefined) {
        return <Pending rows={3} />;
    }

    const {pages} = members.data;
    const items: readonly Member[] = pages.flatMap(page => page.items);

    /** The places that an application is limited to. Nothing else can be narrowed. */
    function listPlaces({kind, environmentIds = []}: Member): string {
        if (environmentIds.length > 0) {
            return environmentIds.map(place => findEnvironment(place)?.name ?? "One you cannot see").join(", ");
        }

        return kind === "instance" ? "–" : "All";
    }

    function drawMenu(member: Member): ReactNode {
        const found: ScopeNode | undefined = findScope(member.id);

        if (found !== undefined) {
            return <ScopeItems node={found} holder={node} onIntend={setAction} />;
        }

        return editable && (
            <Item icon="close" onSelect={() => setAction({kind: "exclude", node, member})}>Remove from {name}</Item>
        );
    }

    const columns: readonly Column<Member>[] = [
        {
            key: "name",
            label: "Name",
            render: member => <MemberName member={member} />,
            sort: member => member.name,
        },
        {
            key: "home",
            label: "Belongs to",
            render: ({home}) => (
                <span className="text-ink-soft">
                    {describeHome(home, root).replace("Belongs to ", "").replace(/^a /, "A ")}
                </span>
            ),
            sort: ({home}) => home?.name,
        },
        {key: "environments", label: "Environments", render: listPlaces, sort: listPlaces},
        {
            key: "instances",
            label: "Instances",
            render: ({instances, waiting}) => (
                <span className="inline-flex flex-wrap items-center gap-x-3">
                    {instances}
                    {waiting > 0 && (
                        <Status tone="waiting">{waiting === 1 ? "1 waits" : `${waiting} wait`} for approval</Status>
                    )}
                </span>
            ),
            sort: ({instances}) => instances,
        },
    ];

    return (
        <>
            <RuleLine node={node} editable={editable} />
            {items.length > 0 && (
                <DataTable
                    label="Also included"
                    rows={items}
                    columns={columns}
                    identify={member => member.id}
                    describe={member => member.name}
                    order="name"
                    memory="members"
                    menu={drawMenu}
                />
            )}
            <More query={members} label="Load more" />
            {pages[0]?.incomplete === true && (
                <p className="mt-2 text-note text-ink-mute">This group also includes something that you cannot see.</p>
            )}
            {action !== undefined && (
                <ScopeDialogs action={action} onIntend={setAction} onClose={() => setAction(undefined)} />
            )}
        </>
    );
}

function MemberName({member}: {readonly member: Member}): ReactElement {
    const {slug, findScope} = useWorkspace();
    const {kind, id, name} = member;
    const style = "font-medium decoration-edge underline-offset-3 hover:underline";

    return (
        <span className="inline-flex items-baseline gap-2">
            <Icon name={kind} className="self-center text-ink-mute" />
            {kind === "instance" && (
                <Link
                    to="/$workspace/instances/$instanceId"
                    params={{workspace: slug, instanceId: id}}
                    search={previous => ({env: previous.env})}
                    data-resource
                    className={style}
                >
                    {name}
                </Link>
            )}
            {kind !== "instance" && findScope(id) !== undefined && (
                <Link
                    to="/$workspace/scopes/$scopeId/$view"
                    params={{workspace: slug, scopeId: id, view: "state"}}
                    search={previous => ({env: previous.env})}
                    data-resource
                    className={style}
                >
                    {name}
                </Link>
            )}
            {kind !== "instance" && findScope(id) === undefined && <span className="font-medium">{name}</span>}
        </span>
    );
}

interface RuleProps {
    readonly node: ScopeNode;
    readonly editable: boolean;
}

function RuleLine({node, editable}: RuleProps): ReactElement | null {
    const {id, findScope, findEnvironment} = useWorkspace();
    const {data} = useQuery(groupQuery(id, node.scope.id));
    const [editing, setRuleOpen] = useState(false);

    if (data?.rule === undefined) {
        return null;
    }

    const rule: string = describeRule(data.rule, {
        nameApplication: scopeId => findScope(scopeId)?.scope.name,
        nameEnvironment: environmentId => findEnvironment(environmentId)?.name,
    });

    return (
        <div className="flex flex-wrap items-center gap-x-3 border-t border-edge py-2.5">
            <p><span className="font-medium">By rule:</span> every instance {rule}</p>
            {editable && <Button small onClick={() => setRuleOpen(true)}>Edit rule</Button>}
            {editing && <RuleDialog node={node} onClose={() => setRuleOpen(false)} />}
        </div>
    );
}
