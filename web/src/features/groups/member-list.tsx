import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {groupMembersQuery, groupQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

import {describeHome, describeRule} from "./group-text";
import {ExcludeDialog} from "./include-dialog";
import {RuleDialog} from "./rule-dialog";

type Member = Schema<"GroupMember">;

/** What a group includes from elsewhere. Every row names the home, because the settings come from there. */
export function MemberList({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, name: root, can, findEnvironment} = useWorkspace();
    const {id: scopeId, name} = node.scope;
    const members = useInfiniteQuery(groupMembersQuery(id, scopeId, "included"));
    const [removing, setRemovedMember] = useState<Member>();
    const editable: boolean = can("group.manage", {scopeId});

    if (members.error !== null) {
        return <Failure error={members.error} subject={`what ${name} includes`} retry={members.refetch} />;
    }

    if (members.data === undefined) {
        return <Pending rows={3} />;
    }

    const {pages} = members.data;
    const items: readonly Member[] = pages.flatMap(page => page.items);

    return (
        <>
            <RuleLine node={node} editable={editable} />
            {items.length > 0 && (
                <Ledger label="Also included" columns={["Name", "Lives in", "Environments", "Instances", ""]}>
                    {items.map(member => {
                        const {environmentIds = [], waiting, home} = member;

                        const places: readonly string[] = environmentIds
                            .map(place => findEnvironment(place)?.name ?? "One you cannot see");

                        return (
                            <tr key={member.id}>
                                <Cell><MemberName member={member} /></Cell>
                                <Cell label="Lives in">
                                    <span className="text-ink-soft">
                                        {describeHome(home, root).replace("Lives in ", "").replace(/^a /, "A ")}
                                    </span>
                                </Cell>
                                <Cell label="Environments">
                                    {places.length === 0 ? <EveryPlace kind={member.kind} /> : places.join(", ")}
                                </Cell>
                                <Cell label="Instances">
                                    <span className="inline-flex flex-wrap items-center gap-x-3">
                                        {member.instances}
                                        {waiting > 0 && (
                                            <Status tone="waiting">
                                                {waiting === 1 ? "1 waits" : `${waiting} wait`} for approval
                                            </Status>
                                        )}
                                    </span>
                                </Cell>
                                <Cell>
                                    {editable && (
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="close"
                                            aria-label={`Remove ${member.name} from ${name}`}
                                            onClick={() => setRemovedMember(member)}
                                        />
                                    )}
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            <More query={members} label="Load more" />
            {pages[0]?.incomplete === true && (
                <p className="mt-2 text-note text-ink-mute">This group also includes something that you cannot see.</p>
            )}
            {removing !== undefined && (
                <ExcludeDialog group={node} member={removing} onClose={() => setRemovedMember(undefined)} />
            )}
        </>
    );
}

/** Only an application can be narrowed to environments. An instance is in one, which its name already tells. */
function EveryPlace({kind}: {readonly kind: Member["kind"]}): ReactElement {
    return kind === "instance" ? <span className="text-ink-mute">–</span> : <>All</>;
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
