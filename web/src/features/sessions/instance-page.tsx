import {useQuery} from "@tanstack/react-query";
import {Link, useParams, useSearch} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {agentsQuery, instanceQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {InstancePluginPanels} from "@/features/extensions/placement/plugin-slot";
import {assessInstance} from "@/features/fleet/condition";
import {explainPower, useInstanceActions, useInstanceRights} from "@/features/fleet/instance-actions";
import {AgentLink} from "@/features/fleet/instance-table";
import {ScopeLink} from "@/features/fleet/scope-link";
import {RecordList} from "@/features/history/record-list";
import {InstanceLive} from "@/features/loop/live-status";
import {InstanceDeviation} from "@/features/loop/loop-summary";
import {useConcerned} from "@/features/loop/loop-use";
import {LoopView} from "@/features/loop/loop-view";
import {Button} from "@/ui/button";
import {Menu} from "@/ui/menu";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {Status} from "@/ui/status";
import {ViewTabs} from "@/ui/view-tabs";

import {rememberCommand} from "./command-field";
import {ConsoleView} from "./console-view";
import {FilesView} from "./files-view";
import {OverviewView} from "./overview-view";
import {resolveAccess, nameProvider, useProvider, type SessionAccess, type SessionView} from "./session-access";
import {SettingsView} from "./settings-view";

type Instance = Schema<"Instance">;

const LABELS: Readonly<Record<SessionView, string>> = {
    overview: "Overview",
    console: "Console",
    files: "Files",
    loop: "Live changes",
    activity: "Activity",
    settings: "Settings",
};

const ORDER: readonly SessionView[] = ["overview", "console", "files", "loop", "activity", "settings"];

export function InstancePage(): ReactElement {
    const {id} = useWorkspace();
    const {instanceId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(instanceQuery(id, instanceId));

    if (error !== null && data === undefined) {
        return <div className="px-4 pt-4 sm:px-6"><Failure error={error} subject="this instance" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-6"><Pending /></div>;
    }

    return <InstanceSession key={data.id} instance={data} />;
}

function InstanceSession({instance}: {readonly instance: Instance}): ReactElement {
    const {id, slug, can, holds, findScope, findEnvironment} = useWorkspace();
    const {view: requested} = useParams({strict: false});
    const {file} = useSearch({strict: false});
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});

    /** Kept here so that they survive a look at the files, and nowhere else, because they may hold secrets. */
    const [commands, setSentCommands] = useState<readonly string[]>([]);
    const access: SessionAccess = resolveAccess(can, instance);
    const agent = agents.data?.find(item => item.id === instance.agentId);
    const {name, agentId, applicationId, environmentId} = instance;
    const {tone, label} = assessInstance(instance);

    const watched: boolean = useConcerned({
        node: findScope(applicationId),
        environmentId,
        instanceId: instance.id,
    });

    const view: SessionView = requested === "files"
        || requested === "console"
        || requested === "loop"
        || requested === "activity"
        || requested === "settings"
        ? requested
        : "overview";

    const views: readonly SessionView[] = ORDER.filter(key => key === "loop"
        ? watched || view === "loop"
        : access.views.includes(key));

    const {power} = useInstanceRights()(instance);
    const {menu, run, dialogs} = useInstanceActions(false);
    const items = menu(instance);
    const reason: string | undefined = explainPower(instance);

    return (
        <Page
            fill={view === "console" || view === "files"}
            brief={view === "files" && file !== undefined}
            title={name}
            crumbs={[]}
            actions={(
                <>
                    {power && !instance.desired.running && (
                        <Button icon="start" reason={reason} onClick={() => run(instance, "start")}>Start</Button>
                    )}
                    {power && instance.desired.running && (
                        <>
                            <Button icon="restart" reason={reason} onClick={() => run(instance, "restart")}>
                                Restart
                            </Button>
                            <Button icon="stop" reason={reason} onClick={() => run(instance, "stop")}>Stop</Button>
                        </>
                    )}
                    {items !== null && (
                        <Menu trigger={<Button icon="more" aria-label={`Actions for ${name}`} />}>{items}</Menu>
                    )}
                </>
            )}
            summary={(
                <>
                    <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
                        <Status tone={tone}>{label}</Status>
                        {instance.operationId !== undefined && (
                            <Link
                                to="/$workspace/operations/$operationId"
                                params={{workspace: slug, operationId: instance.operationId}}
                                search={previous => ({env: previous.env})}
                                className="underline decoration-edge underline-offset-3 hover:text-ink"
                            >
                                Follow
                            </Link>
                        )}
                        <InstanceDeviation instance={instance} />
                        <span>
                            <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                            {" in "}
                            {findEnvironment(environmentId)?.name ?? "a removed environment"}
                        </span>
                        {instance.holds !== undefined && instance.holds.length > 0 && (
                            <span className="text-warn">
                                {instance.holds[0]?.reason}
                                {instance.holds.length > 1 && ` and ${instance.holds.length - 1} more`}
                            </span>
                        )}
                        {agentId !== undefined && holds("agent.read") && (
                            <span>
                                On <AgentLink agentId={agentId} name={agent?.name} />
                            </span>
                        )}
                    </span>
                    {watched && view === "overview" && (
                        <div className="mt-2">
                            <InstanceLive applicationId={applicationId} environmentId={environmentId} />
                        </div>
                    )}
                </>
            )}
            tabs={(
                <ViewTabs
                    label="Instance"
                    tabs={views.map(key => ({
                        key,
                        label: LABELS[key],
                        selected: key === view,
                        link: {
                            to: "/$workspace/instances/$instanceId/$view",
                            params: {workspace: slug, instanceId: instance.id, view: key},
                        },
                    }))}
                />
            )}
        >
            {dialogs}
            <SessionContent
                instance={instance}
                access={access}
                view={view}
                commands={commands}
                onCommand={command => setSentCommands(current => rememberCommand(current, command))}
            />
            <InstancePluginPanels
                scopeId={applicationId}
                scopeName={findScope(applicationId)?.scope.name ?? "Application"}
                instanceId={instance.id}
                instanceName={instance.name}
            />
        </Page>
    );
}

interface ContentProps {
    readonly instance: Instance;
    readonly access: SessionAccess;
    readonly view: SessionView;
    readonly commands: readonly string[];
    readonly onCommand: (command: string) => void;
}

/** Shows a view, or says why this instance or this reader has none. */
function SessionContent({instance, access, view, commands, onCommand}: ContentProps): ReactElement {
    const {id} = useWorkspace();
    const provider = useProvider(instance);
    const {applicationId, environmentId, desired, agentId, observed} = instance;

    if (view === "overview") {
        return <OverviewView instance={instance} />;
    }

    if (view === "settings") {
        return <SettingsView instance={instance} />;
    }

    if (view === "loop") {
        return <LoopView subject="instance" place={{scopeId: applicationId, environmentId, instanceId: instance.id}} />;
    }

    if (view === "activity") {
        return access.views.includes(view)
            ? <RecordList chain={id} place={{instanceId: instance.id}} />
            : (
                <Empty title="You cannot read this activity">
                    The audit log shows who did what, so reading it needs its own permission. A workspace administrator
                    can give you access for this application and environment.
                </Empty>
            );
    }

    if (!access.views.includes(view)) {
        return (
            <Empty title={view === "console" ? "You cannot read this console" : "You cannot read these files"}>
                {view === "console"
                    ? "An application may write anything to its console, so reading it needs its own permission. "
                    : "An application may store anything in its files, so reading them needs its own permission. "}
                A workspace administrator can give you access for this application and environment.
            </Empty>
        );
    }

    if (agentId === undefined) {
        return (
            <Empty title="This instance has no machine yet">
                It is waiting for a machine that can run it. Its console and files become available once it is placed.
            </Empty>
        );
    }

    if (desired.removed) {
        return (
            <Empty title="This instance is being removed">
                Its console and files are no longer available.
            </Empty>
        );
    }

    if (instance.holds !== undefined && instance.holds.length > 0) {
        return (
            <Empty title="This instance is on hold">
                {instance.holds[0]?.reason}. Its console and files return when the hold is released from the overview.
            </Empty>
        );
    }

    if (view === "files") {
        return provider?.capabilities.has("files") === false
            ? (
                <Empty title="Files are not available here">
                    It runs with {nameProvider(provider.name)}, which gives Runtime no access to live files.
                </Empty>
            )
            : <FilesView key={agentId} instance={instance} access={access} provider={provider} />;
    }

    if (observed.state === "managed" || (provider !== undefined
        && !provider.capabilities.has("output") && !provider.capabilities.has("console"))) {
        return (
            <Empty title="This instance has no console">
                Runtime only maintains its files, so there is no process whose output it could show.
            </Empty>
        );
    }

    return (
        <ConsoleView
            key={agentId}
            instance={instance}
            access={access}
            provider={provider}
            commands={commands}
            onCommand={onCommand}
        />
    );
}
