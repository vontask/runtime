import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {listApplications, type ScopeNode} from "@/api/access";
import {targetsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {FleetTable} from "@/features/fleet/fleet-table";
import {MemberList} from "@/features/groups/member-list";
import {Button} from "@/ui/button";
import {ContextMenu} from "@/ui/menu";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

import {ScopeDialogs, ScopeItems, type ScopeAction} from "./scope-actions";
import {ScopeDialog, type ScopeIntent} from "./scope-dialog";

/** What a group contains. The two kinds of member get a part each once there is something to tell apart. */
export function GroupState({node}: {readonly node: ScopeNode}): ReactElement {
    const {scope, children} = node;

    if (!scope.includes) {
        return <HomeState node={node} />;
    }

    return (
        <>
            {children.length > 0 && (
                <div id="home" className="scroll-mt-6">
                    <Section title="Lives here" note="Uses this group's settings.">
                        <HomeState node={node} />
                    </Section>
                </div>
            )}
            <div id="included" className={`scroll-mt-6 ${children.length > 0 ? "mt-9" : ""}`}>
                <Section title="Also included" note="Managed here, settings come from elsewhere.">
                    <MemberList node={node} />
                </Section>
            </div>
        </>
    );
}

/** What lives in a group and how it is running, one column for each environment. */
function HomeState({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, slug, name, can} = useWorkspace();
    const {scope, children} = node;
    const [intent, setScopeIntent] = useState<ScopeIntent>();
    const [action, setAction] = useState<ScopeAction>();
    const targets = useQuery({...targetsQuery(id), enabled: listApplications(node).length > 0});

    if (children.length === 0) {
        return (
            <>
                <Empty
                    title={scope.kind === "root" ? "No applications yet" : `${scope.name} is empty`}
                    action={can("scope.manage", {scopeId: scope.id}) && (
                        <>
                            <Button tone="primary" onClick={() => setScopeIntent({kind: "application", node})}>
                                New application
                            </Button>
                            <Button onClick={() => setScopeIntent({kind: "group", node})}>New group</Button>
                        </>
                    )}
                >
                    An application is one thing you run, such as a bot, a website, or a game server. Groups hold
                    applications that share configuration.
                </Empty>
                {intent !== undefined && <ScopeDialog intent={intent} onClose={() => setScopeIntent(undefined)} />}
            </>
        );
    }

    if (targets.error !== null) {
        const subject: string = `what ${scope.kind === "root" ? name : scope.name} runs`;

        return <Failure error={targets.error} subject={subject} retry={targets.refetch} />;
    }

    if (targets.isLoading) {
        return <Pending rows={Math.min(8, children.length)} />;
    }

    return (
        <>
            <FleetTable
                nodes={children}
                targets={targets.data ?? []}
                renderName={member => (
                    <ContextMenu items={<ScopeItems node={member} onIntend={setAction} />}>
                        <Link
                            to="/$workspace/scopes/$scopeId/$view"
                            params={{workspace: slug, scopeId: member.scope.id, view: "state"}}
                            search={previous => ({env: previous.env})}
                            data-resource
                            className="font-medium decoration-edge underline-offset-3 hover:underline"
                        >
                            {member.scope.name}
                        </Link>
                    </ContextMenu>
                )}
            />
            {action !== undefined && (
                <ScopeDialogs action={action} onIntend={setAction} onClose={() => setAction(undefined)} />
            )}
        </>
    );
}
