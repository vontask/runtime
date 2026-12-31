import {useQuery} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {Fragment, useState} from "react";
import type {ReactElement} from "react";

import {listApplications, traceLineage, type ScopeNode} from "@/api/access";
import {ApiError} from "@/api/client";
import {policiesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ConfigurationView} from "@/features/configuration/configuration-view";
import {PolicyView} from "@/features/governance/policy-view";
import {DeployDialog} from "@/features/releases/deploy-dialog";
import {ReleasesView} from "@/features/releases/releases-view";
import {Button} from "@/ui/button";
import {Failure} from "@/ui/notice";
import {ViewTabs} from "@/ui/view-tabs";

import {ApplicationState} from "./application-state";
import {GroupState} from "./group-state";
import {ScopeDialog, type ScopeIntent} from "./scope-dialog";
import {isView, type ScopeView} from "./scope-view";

const TABS: readonly {readonly view: ScopeView; readonly label: string}[] = [
    {view: "state", label: "Running"},
    {view: "configuration", label: "Configuration"},
    {view: "releases", label: "Releases"},
    {view: "policies", label: "Policies"},
];

function ScopeTrail({node}: {readonly node: ScopeNode}): ReactElement {
    const {slug, name} = useWorkspace();
    const ancestors: readonly ScopeNode[] = traceLineage(node).slice(0, -1);

    return (
        <nav aria-label="Path" className="flex flex-wrap items-center">
            {ancestors.map(({scope}) => (
                <Fragment key={scope.id}>
                    <Link
                        to="/$workspace/scopes/$scopeId/$view"
                        params={{workspace: slug, scopeId: scope.id, view: "state"}}
                        search={previous => ({env: previous.env})}
                        className="rounded-xs hover:text-ink hover:underline"
                    >
                        {scope.kind === "root" ? name : scope.name}
                    </Link>
                    <span aria-hidden="true" className="mx-1.5">/</span>
                </Fragment>
            ))}
        </nav>
    );
}

export function ScopePage(): ReactElement {
    const {id, slug, name, environment, findScope, can, holds} = useWorkspace();
    const {scopeId = "", view: segment} = useParams({strict: false});
    const [deploying, setDeployOpen] = useState(false);
    const [intent, setScopeIntent] = useState<ScopeIntent>();
    const policies = useQuery({...policiesQuery(id), enabled: holds("config.read")});
    const node: ScopeNode | undefined = findScope(scopeId);

    if (node === undefined) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure
                    error={new ApiError("not_found", "The scope was not found.", 404)}
                    subject="this application or group"
                />
            </div>
        );
    }

    const {scope} = node;
    const application: boolean = scope.kind === "application";
    const view: ScopeView = isView(segment) && (application || segment !== "releases") ? segment : "state";
    const title: string = scope.kind === "root" ? name : scope.name;
    const count: number = listApplications(node).length;

    // A policy above also decides here, but only a scope that holds one needs a page for it.
    const governed: boolean = view === "policies"
        || (policies.data?.some(policy => policy.scopeId === scopeId) ?? false);

    const tabs = TABS.filter(tab => (tab.view !== "releases" || application) && (tab.view !== "policies" || governed));

    const deployable: boolean = application
        && environment !== undefined
        && can("deployment.create", {scopeId, environmentId: environment.id});

    return (
        <div className="pb-24">
            <title>{`${title} · Vontask Runtime`}</title>
            <header className="px-4 pt-5 sm:px-8 sm:pt-6">
                <div className="min-h-5.5 text-ink-mute">
                    {node.parent === undefined ? "Workspace" : <ScopeTrail node={node} />}
                </div>
                <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
                    <div className="min-w-0">
                        <h1 className="text-name font-semibold tracking-[-0.02em] break-words">{title}</h1>
                        {!application && (
                            <p className="mt-1 text-ink-soft">
                                {count === 1 ? "1 application" : `${count} applications`} inside
                            </p>
                        )}
                    </div>
                    <div className="flex gap-2 pt-1">
                        {!application && can("scope.manage", {scopeId}) && (
                            <>
                                <Button onClick={() => setScopeIntent({kind: "group", node})}>New group</Button>
                                <Button
                                    tone="primary"
                                    icon="add"
                                    onClick={() => setScopeIntent({kind: "application", node})}
                                >
                                    New application
                                </Button>
                            </>
                        )}
                        {deployable && (
                            <Button tone="primary" icon="deployment" onClick={() => setDeployOpen(true)}>
                                Deploy to {environment?.name}
                            </Button>
                        )}
                    </div>
                </div>
                <ViewTabs
                    label={`${title} pages`}
                    tabs={tabs.map(tab => ({
                        key: tab.view,
                        label: tab.view === "state" && !application ? "Contents" : tab.label,
                        selected: tab.view === view,
                        link: {
                            to: "/$workspace/scopes/$scopeId/$view",
                            params: {workspace: slug, scopeId, view: tab.view},
                        },
                    }))}
                />
            </header>
            {view === "configuration" && <ConfigurationView key={scopeId} node={node} />}
            {view === "state" && (
                <div className="px-4 pt-6 sm:px-8">
                    {application ? <ApplicationState key={scopeId} node={node} /> : <GroupState node={node} />}
                </div>
            )}
            {view === "releases" && <div className="px-4 pt-6 sm:px-8"><ReleasesView key={scopeId} node={node} /></div>}
            {view === "policies" && <div className="px-4 pt-6 sm:px-8"><PolicyView key={scopeId} node={node} /></div>}
            {deploying && environment !== undefined && (
                <DeployDialog node={node} environment={environment} onClose={() => setDeployOpen(false)} />
            )}
            {intent !== undefined && <ScopeDialog intent={intent} onClose={() => setScopeIntent(undefined)} />}
        </div>
    );
}
