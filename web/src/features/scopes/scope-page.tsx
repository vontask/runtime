import {useQuery} from "@tanstack/react-query";
import {Link, Navigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {listApplications, reachesIncluded, traceLineage, type ScopeNode} from "@/api/access";
import {ApiError} from "@/api/client";
import {groupQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {useBranding} from "@/features/branding/branding";
import {listLeftOut, useDraft} from "@/features/drafts/working-draft";
import {ScopePluginPanels} from "@/features/extensions/placement/plugin-slot";
import {ConfigurationView} from "@/features/configuration/configuration-view";
import {AlsoLine} from "@/features/groups/also-line";
import {countNoun} from "@/features/groups/group-text";
import {HoldNotice} from "@/features/fleet/holds";
import {InstanceList} from "@/features/groups/instance-list";
import {locateScope} from "@/features/loop/loop-place";
import {useConcerned} from "@/features/loop/loop-use";
import {LoopView} from "@/features/loop/loop-view";
import {MonitoringPanel} from "@/features/monitoring/monitoring-page";
import {DeployDialog} from "@/features/releases/deploy-dialog";
import {ReleasesView} from "@/features/releases/releases-view";
import {Button, buttonClass, type ButtonTone} from "@/ui/button";
import {Item, Menu} from "@/ui/menu";
import {Empty, Failure} from "@/ui/notice";
import {Crumbs, Page} from "@/ui/page";
import {Status} from "@/ui/status";
import {ViewTabs} from "@/ui/view-tabs";

import {ApplicationState} from "./application-state";
import {useFormer} from "./former";
import {GroupState} from "./group-state";
import {ScopeActivity} from "./scope-activity";
import {ScopeSettings} from "./scope-settings";
import {ScopeDialogs, ScopeItems, type ScopeAction} from "./scope-actions";
import {findArea, pickTab, pickView, type ScopeView} from "./scope-view";

const TABS: readonly {readonly view: ScopeView; readonly label: string}[] = [
    {view: "state", label: "Overview"},
    {view: "instances", label: "Instances"},
    {view: "configuration", label: "Configuration"},
    {view: "releases", label: "Releases"},
    {view: "loop", label: "Live changes"},
    {view: "activity", label: "Activity"},
    {view: "settings", label: "Settings"},
];

/** The ancestors of a scope, for the breadcrumbs in the top bar. */
function listCrumbs(node: ScopeNode, slug: string, workspaceName: string): readonly ReactElement[] {
    return traceLineage(node).slice(0, -1).map(({scope}) => (
        <Link
            to="/$workspace/scopes/$scopeId/$view"
            params={{workspace: slug, scopeId: scope.id, view: "state"}}
            search={previous => ({env: previous.env})}
            className="rounded-xs hover:text-ink"
        >
            {scope.kind === "root" ? workspaceName : scope.name}
        </Link>
    ));
}

/** Counts what is in a group. Only a group that reaches something included has more than one kind to tell apart. */
function GroupSummary({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {id: scopeId, kind} = node.scope;
    const mixed: boolean = kind === "group" && reachesIncluded(node);
    const {data} = useQuery({...groupQuery(id, scopeId), enabled: mixed});
    const count: number = listApplications(node).length;

    if (!mixed || data === undefined) {
        return <p className="mt-1 text-ink-soft">{count === 0 ? "No applications" : countNoun(count, "application")} inside</p>;
    }

    const {homeApplications: home, includedApplications: included, instances, waiting, incomplete} = data;

    return (
        <div className="mt-1 flex flex-wrap items-center gap-x-4 text-ink-soft">
            <p>
                {countNoun(home, "application")} {home === 1 ? "lives" : "live"} here
                {included > 0 && `, ${included} more ${included === 1 ? "is" : "are"} included`}
            </p>
            <p>{countNoun(instances, "instance")}{incomplete && " that you can see"}</p>
            {waiting > 0 && (
                <Status tone="waiting">
                    {waiting} {waiting === 1 ? "waits" : "wait"} for{" "}
                    {can("access.manage", {scopeId})
                        ? (
                            <Link
                                to="/$workspace/settings/$section"
                                params={{workspace: slug, section: "members"}}
                                className="underline decoration-edge underline-offset-3 hover:text-ink"
                            >
                                approval
                            </Link>
                        )
                        : "approval"}
                </Status>
            )}
        </div>
    );
}

interface DeployProps {
    /** Where the reader may deploy the application. */
    readonly places: readonly Environment[];
    /** Whether the page shows one environment, which the button then names. */
    readonly named: boolean;
    /** Whether a draft holds changes that a deployment would leave out. Reviewing them then comes first. */
    readonly drafted: boolean;
    readonly onChoose: (environment: Environment) => void;
}

/** Deploys where the page is, and asks for the environment on a page that shows all of them. */
function DeployControl({places, named, drafted, onChoose}: DeployProps): ReactElement | null {
    const [first] = places;
    const tone: ButtonTone = drafted ? "plain" : "primary";

    if (first === undefined) {
        return null;
    }

    if (named || places.length === 1) {
        return (
            <Button tone={tone} icon="deployment" onClick={() => onChoose(first)}>Deploy to {first.name}</Button>
        );
    }

    return (
        <Menu trigger={<Button tone={tone} icon="deployment">Deploy</Button>}>
            {places.map(item => (
                <Item key={item.id} icon="environment" onSelect={() => onChoose(item)}>{item.name}</Item>
            ))}
        </Menu>
    );
}

export function ScopePage(): ReactElement {
    const {slug, name, environment, environments, findScope, can, holds} = useWorkspace();
    const {scopeId = "", view: segment} = useParams({strict: false});
    const {applicationName} = useBranding();
    const {changes} = useDraft();
    const [deploying, setDeployPlace] = useState<Environment>();
    const [intent, setScopeIntent] = useState<ScopeAction>();
    const node: ScopeNode | undefined = findScope(scopeId);
    const watched: boolean = useConcerned({node, environmentId: environment?.id});
    const former = useFormer(node === undefined).get(scopeId);

    if (node === undefined && former !== undefined) {
        const restorable: boolean = former.deletedAt === undefined;

        return (
            <Page title={former.name}>
                <Empty
                    title={`${former.name} is ${restorable ? "archived" : "deleted"}`}
                    action={restorable && (
                        <Link
                            to="/$workspace/settings/$section"
                            params={{workspace: slug, section: "archive"}}
                            className={buttonClass()}
                        >
                            Open the archive
                        </Link>
                    )}
                >
                    Its revisions, releases, and audit records remain. It was at {former.path}.
                </Empty>
            </Page>
        );
    }

    if (node === undefined) {
        return (
            <Page title="Not found">
                <Failure
                    error={new ApiError("not_found", "This application or group was not found.", 404)}
                    subject="this application or group"
                />
            </Page>
        );
    }

    const {scope} = node;
    const application: boolean = scope.kind === "application";
    const view: ScopeView = pickView(segment, scope.kind);
    const current: ScopeView = pickTab(view, scope.kind);
    const area = scope.kind === "root" ? findArea(segment) : undefined;
    const title: string = scope.kind === "root" ? name : scope.name;

    if (area !== undefined) {
        return <Navigate to={area} params={{workspace: slug}} search={previous => previous} replace />;
    }

    // The workspace has areas of its own for everything but its configuration.
    const tabs = TABS.filter(tab => (tab.view !== "releases" || application)
        && (tab.view !== "instances" || scope.kind === "group")
        && (tab.view !== "loop" || (scope.kind !== "root" && (watched || view === "loop")))
        && (tab.view !== "activity" || (scope.kind !== "root" && can("audit.read", {scopeId})))
        && (tab.view !== "settings" || scope.kind !== "root" || current === "settings"));

    const manageable: boolean = can("instance.control", {scopeId})
        || (scope.kind !== "root" && (can("scope.manage", {scopeId}) || holds("group.manage")));

    const places: readonly Environment[] = (environment === undefined ? environments : [environment])
        .filter(item => application && can("deployment.create", {scopeId, environmentId: item.id}));

    return (
        <div className={view === "configuration" ? "flex h-full min-h-120 flex-col max-md:min-h-148" : "pb-24"}>
            <title>{`${title} · ${applicationName}`}</title>
            <header className="px-4 pt-4 sm:px-6">
                <Crumbs title={title} crumbs={listCrumbs(node, slug, name)} />
                <div className="flex items-start justify-between gap-x-6 gap-y-3 max-sm:flex-wrap">
                    <div className="min-w-0">
                        <h1 className="text-name font-semibold tracking-[-0.01em] break-words">{title}</h1>
                        {!application && <GroupSummary node={node} />}
                        <div className="mt-0.5 text-ink-mute empty:hidden"><AlsoLine node={node} /></div>
                    </div>
                    <div className="flex shrink-0 flex-wrap gap-2">
                        {manageable && (
                            <Menu trigger={<Button icon="more" aria-label={`More for ${title}`} />}>
                                <ScopeItems node={node} onIntend={setScopeIntent} />
                            </Menu>
                        )}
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
                        <DeployControl
                            places={places}
                            named={environment !== undefined}
                            drafted={places.some(place => listLeftOut(changes, node, place.id).length > 0)}
                            onChoose={setDeployPlace}
                        />
                    </div>
                </div>
                <HoldNotice scopeId={scopeId} name={title} />
                <ViewTabs
                    label={`${title} pages`}
                    tabs={tabs.map(tab => ({
                        key: tab.view,
                        label: tab.label,
                        selected: tab.view === current,
                        link: {
                            to: "/$workspace/scopes/$scopeId/$view",
                            params: {workspace: slug, scopeId, view: tab.view},
                        },
                    }))}
                />
            </header>
            {view === "configuration" && (
                <div className="flex min-h-0 flex-1 flex-col px-4 py-4 sm:px-6">
                    <ConfigurationView key={scopeId} node={node} />
                </div>
            )}
            {view === "state" && (
                <div className="px-4 pt-4 sm:px-6">
                    {application
                        ? <ApplicationState key={scopeId} node={node} onDeploy={setDeployPlace} />
                        : <GroupState key={scopeId} node={node} />}
                </div>
            )}
            {view === "instances" && <div className="px-4 pt-4 sm:px-6"><InstanceList key={scopeId} node={node} /></div>}
            {view === "monitoring" && (
                <div className="px-4 pt-4 sm:px-6">
                    <MonitoringPanel key={scopeId} scopeId={scopeId} />
                </div>
            )}
            {view === "releases" && <div className="px-4 pt-4 sm:px-6"><ReleasesView key={scopeId} node={node} /></div>}
            {view === "loop" && (
                <div className="px-4 pt-4 sm:px-6">
                    <LoopView
                        key={scopeId}
                        place={locateScope(scopeId, {findScope, environment})}
                        subject={application ? "application" : "group"}
                    />
                </div>
            )}
            {(view === "settings" || view === "policies") && (
                <ScopeSettings node={node} page={view} onIntend={setScopeIntent} />
            )}
            {view === "activity" && (
                <div className="px-4 pt-4 sm:px-6">
                    <ScopeActivity key={scopeId} node={node} />
                </div>
            )}
            {scope.kind === "group" && (
                <ScopePluginPanels scopeId={scope.id} scopeKind="group" scopeName={scope.name} />
            )}
            {scope.kind === "application" && (
                <ScopePluginPanels scopeId={scope.id} scopeKind="application" scopeName={scope.name} />
            )}
            {deploying !== undefined && (
                <DeployDialog node={node} environment={deploying} onClose={() => setDeployPlace(undefined)} />
            )}
            {intent !== undefined && (
                <ScopeDialogs action={intent} onIntend={setScopeIntent} onClose={() => setScopeIntent(undefined)} />
            )}
        </div>
    );
}
