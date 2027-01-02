import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {listApplications, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {targetsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {assessInstance, needsAttention, rankTone} from "@/features/fleet/condition";
import {InstanceTable} from "@/features/fleet/instance-table";
import {useGroupInstances} from "@/features/groups/group-instances";
import {countNoun} from "@/features/groups/group-text";
import {MemberList} from "@/features/groups/member-list";
import {Button, buttonClass} from "@/ui/button";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

import {MemberTree} from "./member-tree";
import {ScopeDialog, type ScopeIntent} from "./scope-dialog";
import {WorkspaceGuide} from "./workspace-guide";

/** What a group contains. The two kinds of member get a part each once there is something to tell apart. */
export function GroupState({node}: {readonly node: ScopeNode}): ReactElement {
    const {holds} = useWorkspace();
    const {scope, children} = node;

    if (scope.kind === "root") {
        return (
            <>
                <WorkspaceGuide node={node} />
                <HomeState node={node} />
            </>
        );
    }

    return (
        <>
            {holds("instance.read") && <ConcernList node={node} />}
            {!scope.includes && children.length === 0 && <HomeState node={node} />}
            {!scope.includes && children.length > 0 && (
                <Section title="Applications and groups">
                    <HomeState node={node} />
                </Section>
            )}
            {scope.includes && children.length > 0 && (
                <div id="home" className="mt-7 scroll-mt-6 first:mt-0">
                    <Section title="Belongs here" note="Uses this group's settings.">
                        <HomeState node={node} />
                    </Section>
                </div>
            )}
            {scope.includes && (
                <div id="included" className="mt-7 scroll-mt-6 first:mt-0">
                    <Section title="Also included" note="Managed here, settings come from elsewhere.">
                        <MemberList node={node} />
                    </Section>
                </div>
            )}
        </>
    );
}

/** A longer list belongs on the page of instances, which can filter it. */
const SHOWN = 5;

/** The instances of a group that need a person, the most urgent first. Absent when there are none. */
function ConcernList({node}: {readonly node: ScopeNode}): ReactElement | null {
    const {slug, environment} = useWorkspace();
    const {data, error, refetch} = useGroupInstances(node);

    function measure(instance: Schema<"Instance">): number {
        return rankTone(assessInstance(instance).tone);
    }

    const concerns: readonly Schema<"Instance">[] = (data ?? [])
        .filter(instance => needsAttention(assessInstance(instance).tone))
        .toSorted((left, right) => measure(right) - measure(left));

    const {length} = concerns;

    if (length === 0) {
        return null;
    }

    return (
        <Section
            title={`${countNoun(length, "instance")} ${length === 1 ? "needs" : "need"} attention`}
            actions={length > SHOWN && (
                <Link
                    to="/$workspace/scopes/$scopeId/$view"
                    params={{workspace: slug, scopeId: node.scope.id, view: "instances"}}
                    search={previous => ({env: previous.env, state: "attention"})}
                    className={buttonClass("plain", true)}
                >
                    Show all {length}
                </Link>
            )}
        >
            <InstanceTable
                query={{data: concerns.slice(0, SHOWN), error, refetch}}
                hidden={environment === undefined ? ["agent"] : ["agent", "environment"]}
                empty={null}
            />
        </Section>
    );
}

/** What lives in a group and how it is running, one column for each environment. */
function HomeState({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, name, can} = useWorkspace();
    const {scope, children} = node;
    const [intent, setScopeIntent] = useState<ScopeIntent>();
    const targets = useQuery({...targetsQuery(id), enabled: listApplications(node).length > 0});

    if (children.length === 0) {
        return (
            <>
                <Empty
                    title={scope.kind === "root" ? "No applications yet" : `${scope.name} is empty`}
                    action={can("scope.manage", {scopeId: scope.id}) && (
                        <>
                            <Button icon="add" onClick={() => setScopeIntent({kind: "application", node})}>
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

    return <MemberTree node={node} targets={targets.data ?? []} />;
}
