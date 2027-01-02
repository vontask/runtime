import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {loopTargetsQuery, policiesQuery, type LoopPlace} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {FileList} from "@/features/discovery/file-list";
import {SearchList} from "@/features/discovery/search-list";
import {countNoun} from "@/features/groups/group-text";
import {buttonClass} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Callout, Empty} from "@/ui/notice";
import {Page} from "@/ui/page";
import {ViewTabs} from "@/ui/view-tabs";

import {useAddress} from "./address";
import {ChangeList} from "./change-list";
import {locateScope} from "./loop-place";
import {TargetList} from "./target-list";

const TABS = [
    {view: "changes", label: "Edits"},
    {view: "applications", label: "Applications"},
    {view: "files", label: "Other files"},
    {view: "searches", label: "Searches"},
] as const;

/** Everything that change detection and discovery found in the workspace, what needs a decision first. */
export function LoopPage(): ReactElement {
    const {id, slug, holds} = useWorkspace();
    const {view: segment = "changes"} = useParams({strict: false});
    const [{scope}] = useAddress();
    const workspace = useWorkspace();
    const place: LoopPlace = locateScope(scope, workspace);
    const view = TABS.find(tab => tab.view === segment)?.view ?? "changes";
    const policies = useQuery(policiesQuery(id));
    const unused: boolean = policies.data?.every(policy => policy.kind !== "loop") ?? false;
    const manageable: boolean = holds("policy.manage");

    return (
        <Page
            title="Live changes"
            summary={"Someone edited files on running instances. Decide whether each edit becomes part of the "
                + "configuration, is undone, or stays on that instance only."}
            actions={manageable && (
                <Link
                    to="/$workspace/policies/$policyId"
                    params={{workspace: slug, policyId: "new"}}
                    search={previous => ({env: previous.env, scope})}
                    className={buttonClass(unused ? "primary" : "plain")}
                >
                    <Icon name="add" />
                    Add live change policy
                </Link>
            )}
            tabs={(
                <ViewTabs
                    label="Live changes"
                    tabs={TABS.map(tab => ({
                        key: tab.view,
                        label: tab.label,
                        selected: tab.view === view,
                        link: tab.view === "changes"
                            ? {to: "/$workspace/loop", params: {workspace: slug}}
                            : {to: "/$workspace/loop/$view", params: {workspace: slug, view: tab.view}},
                    }))}
                />
            )}
        >
            {view !== "applications" && <SuspensionNote place={place} />}
            {view === "changes" && (
                <ChangeList general place={place} empty={unused ? <Introduction /> : undefined} />
            )}
            {view === "applications" && <TargetList general place={place} />}
            {view === "files" && <FileList general place={place} />}
            {view === "searches" && <SearchList general place={place} />}
        </Page>
    );
}

function Introduction(): ReactElement {
    return (
        <Empty title="Edits on running instances are not watched yet">
            Add a live change policy, and Runtime compares the files on running instances with the published
            configuration. The policy decides what happens when someone edits one: Runtime can record it, ask for
            approval, publish it, or undo it. It can also list files that are not in the configuration.
        </Empty>
    );
}

/** A suspension stops decisions as well, so it is announced wherever changes are listed. */
export function SuspensionNote({place}: {readonly place: LoopPlace}): ReactElement | null {
    const {id, slug} = useWorkspace();
    const {scopeId, groupId, environmentId} = place;

    const {data} = useInfiniteQuery(loopTargetsQuery(id, {
        ...(scopeId === undefined ? {} : {scopeId}),
        ...(groupId === undefined ? {} : {groupId}),
        ...(environmentId === undefined ? {} : {environmentId}),
        suspended: true,
    }));

    const [first] = data?.pages ?? [];
    const count: number = first?.items.length ?? 0;

    if (count === 0) {
        return null;
    }

    return (
        <div className="mb-4">
            <Callout tone="warning">
                Live changes are paused for {count === 1 ? "an application" : countNoun(count, "application")}
                {first?.nextCursor !== undefined && " or more"}, because configured files went
                missing. No edit is published or undone there until someone resumes them.{" "}
                <Link
                    to="/$workspace/loop/$view"
                    params={{workspace: slug, view: "applications"}}
                    search={previous => ({
                        env: previous.env,
                        scope: scopeId ?? groupId,
                        state: "suspended",
                    })}
                    className="font-medium underline underline-offset-3"
                >
                    See what happened
                </Link>
            </Callout>
        </div>
    );
}
