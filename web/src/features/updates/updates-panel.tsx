import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button, buttonClass} from "@/ui/button";
import {Cell, Ledger, More} from "@/ui/ledger";
import {formatExact, Moment} from "@/ui/moment";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {SettingsSection} from "./settings-section";
import {StartDialog} from "./start-dialog";
import {Fact, Notices, ReloadOffer, Replacing} from "./update-parts";
import {agentsQuery, historyQuery, overviewQuery, releaseQuery} from "./update-queries";
import {CHANNELS, isReplacing, RESULT_STATES, RUN_STATES, SELECTIONS, STAGES} from "./update-state";

type Overview = Schema<"UpdateOverview">;

const UPDATERS: Readonly<Record<Schema<"Updater">["state"], string>> = {
    ready: "Ready",
    busy: "Working",
    silent: "Not reporting",
    missing: "Not installed, so update by hand",
};

const STANDINGS: Readonly<Record<Schema<"UpdateStanding">, string>> = {
    current: "",
    behind: "Behind the control plane",
    ahead: "Ahead of the control plane",
    unknown: "Cannot be compared",
};

const CONNECTIONS: Readonly<Record<Schema<"AgentState">, string>> = {
    online: "Online",
    offline: "Offline",
    revoked: "Revoked",
    incompatible: "Incompatible",
};

export function UpdatesPanel(): ReactElement {
    const {data, error, refetch} = useQuery(overviewQuery);

    if (data === undefined) {
        if (isReplacing(error)) {
            return <Replacing />;
        }

        return error === null ? <Pending /> : <Failure error={error} subject="updates" retry={refetch} />;
    }

    return (
        <>
            <ReloadOffer serverVersion={data.version} />
            {isReplacing(error) && <div className="mb-6"><Replacing /></div>}
            <p className="mb-6 max-w-2xl text-ink-soft">
                Updates replace the control plane and its agents. Managed applications keep running while they happen.
            </p>
            <VersionSection overview={data} />
            <AgentSection overview={data} />
            <SettingsSection />
            <HistorySection />
        </>
    );
}

function VersionSection({overview}: {readonly overview: Overview}): ReactElement {
    const {slug} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [starting, setStarting] = useState<Schema<"UpdateSelection"> | undefined>(undefined);
    const {available, activeRun, lastRun, agents, version, updater} = overview;

    const check = useMutation({
        mutationFn: () => unwrap(api.POST("/updates/checks")),
        onSuccess: result => {
            client.setQueryData(overviewQuery.queryKey, result);
            announce("Checked for releases");
        },
        onSettled: () => client.invalidateQueries({queryKey: ["updates"]}),
    });

    const idle: boolean = activeRun === undefined && !overview.development;

    return (
        <Section
            title="Version"
            actions={(
                <>
                    <Button busy={check.isPending} onClick={() => check.mutate()}>Check now</Button>
                    {idle && agents.behind > 0 && (
                        <Button onClick={() => setStarting("agents")}>Update agents</Button>
                    )}
                    {idle && available?.state === "applicable" && (
                        <Button tone="primary" onClick={() => setStarting("all")}>Update</Button>
                    )}
                </>
            )}
        >
            <div className="mb-3 grid gap-2 empty:hidden">
                <Refusal error={check.error} />
                {activeRun !== undefined && (
                    <Callout>
                        <Status tone={RUN_STATES[activeRun.state].tone}>
                            Update to {activeRun.toVersion}: {RUN_STATES[activeRun.state].text.toLowerCase()}
                        </Status>
                        <span className="ml-2">{STAGES[activeRun.stage]}.</span>
                        <Link
                            to="/$workspace/updates/$runId"
                            params={{workspace: slug, runId: activeRun.id}}
                            className={`${buttonClass("plain", true)} ml-3`}
                        >
                            Follow the update
                        </Link>
                    </Callout>
                )}
                <Notices items={overview.notices} />
            </div>
            <dl className="border-t border-edge">
                <Fact label="Installed version">
                    {version}
                    {overview.development && ", a development build, which is never updated"}
                    {overview.installedChannel !== undefined
                        && `, ${CHANNELS[overview.installedChannel].toLowerCase()}`}
                </Fact>
                <Fact label="Channel">
                    {CHANNELS[overview.channel]}
                    {overview.pin !== undefined && `, pinned to ${overview.pin.version}`}
                </Fact>
                <Fact label="Updater">
                    {UPDATERS[updater.state]}
                    {updater.version !== undefined && <span className="text-ink-mute">, version {updater.version}</span>}
                </Fact>
                <Fact label="Available release">
                    {available === undefined ? "None" : <Release release={available} />}
                </Fact>
                {overview.nextAutomaticAt !== undefined && (
                    <Fact label="Automatic installation">{formatExact(overview.nextAutomaticAt)}</Fact>
                )}
                <Fact label="Last successful check">
                    {overview.checkedAt === undefined ? "Never" : <Moment at={overview.checkedAt} />}
                    {overview.checkFailure !== undefined && (
                        <span className="block text-warn">{overview.checkFailure.message}</span>
                    )}
                </Fact>
                {activeRun === undefined && lastRun !== undefined && (
                    <Fact label="Last update">
                        <Link
                            to="/$workspace/updates/$runId"
                            params={{workspace: slug, runId: lastRun.id}}
                            className="mr-3 font-medium underline underline-offset-3"
                        >
                            {lastRun.fromVersion} to {lastRun.toVersion}
                        </Link>
                        <Status tone={RUN_STATES[lastRun.state].tone}>{RUN_STATES[lastRun.state].text}</Status>
                        {lastRun.server?.state === "restored" && (
                            <span className="block text-warn">The update failed. The previous version is running.</span>
                        )}
                    </Fact>
                )}
            </dl>
            {starting !== undefined && (
                <StartDialog
                    selection={starting}
                    version={starting === "agents" ? version : available?.version}
                    onClose={() => setStarting(undefined)}
                />
            )}
        </Section>
    );
}

function Release({release}: {readonly release: Schema<"UpdateRelease">}): ReactElement {
    const {data} = useQuery(releaseQuery(release.version));

    return (
        <>
            <span className="font-semibold">{release.version}</span>
            <span className="text-ink-mute">
                {" "}{CHANNELS[release.channel].toLowerCase()}, published {formatExact(release.publishedAt)}
            </span>
            {release.notesUrl !== undefined && (
                <a
                    href={release.notesUrl}
                    target="_blank"
                    rel="noreferrer"
                    className="ml-2 underline underline-offset-3"
                >
                    Release notes
                </a>
            )}
            {release.reason !== undefined && <span className="block text-warn">{release.reason.message}</span>}
            {data !== undefined && (
                <span className="block text-ink-soft">
                    {data.release.state === "applicable"
                        ? "Can be installed directly."
                        : "Cannot be installed directly."}
                    {data.minimumSource !== undefined && ` Needs version ${data.minimumSource} or later.`}
                    {data.protocolMinimum !== undefined && data.protocolMaximum !== undefined
                        && ` Accepts agent protocols ${data.protocolMinimum} to ${data.protocolMaximum}.`}
                    {data.pendingMigrations === 0 && " Leaves the database unchanged."}
                    {data.pendingMigrations !== undefined && data.pendingMigrations > 0
                        && ` Database migrations to run: ${data.pendingMigrations}.`}
                    {data.signature !== undefined && ` Signature verified for ${data.signature.repository}.`}
                </span>
            )}
        </>
    );
}

function AgentSection({overview}: {readonly overview: Overview}): ReactElement {
    const {data, error, refetch} = useQuery(agentsQuery);
    const {total, current, behind, offline, unmanaged, incompatible} = overview.agents;

    return (
        <Section
            title="Agents"
            note={`${current} of ${total} run the version of the control plane. ${behind} behind, ${offline} offline, `
                + `${incompatible} incompatible, ${unmanaged} without a working updater.`}
        >
            {data === undefined && error !== null && !isReplacing(error) && (
                <Failure error={error} subject="the agents" retry={refetch} />
            )}
            {data === undefined && error === null && <Pending rows={3} />}
            {data !== undefined && data.length === 0 && <p className="py-2 text-ink-mute">No agent is enrolled.</p>}
            {data !== undefined && data.length > 0 && (
                <Ledger label="Agent versions" columns={["Agent", "Version", "Connection", "Updater", "Last update"]}>
                    {data.map(agent => (
                        <tr key={agent.agentId}>
                            <Cell>
                                <span className="font-medium">{agent.name}</span>
                                <p className="text-note text-ink-mute">{agent.workspaceName}</p>
                            </Cell>
                            <Cell label="Version">
                                {agent.version ?? "Not reported"}
                                {agent.standing !== "current" && (
                                    <p className="text-note text-warn">{STANDINGS[agent.standing]}</p>
                                )}
                            </Cell>
                            <Cell label="Connection">
                                <Status tone={agent.state === "online" ? "settled" : "unknown"}>
                                    {CONNECTIONS[agent.state]}
                                </Status>
                            </Cell>
                            <Cell label="Updater">{UPDATERS[agent.updater.state]}</Cell>
                            <Cell label="Last update">
                                {agent.lastResult === undefined ? "None" : (
                                    <Status tone={RESULT_STATES[agent.lastResult.state].tone}>
                                        {RESULT_STATES[agent.lastResult.state].text}
                                    </Status>
                                )}
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
        </Section>
    );
}

function HistorySection(): ReactElement {
    const {slug} = useWorkspace();
    const history = useInfiniteQuery(historyQuery);
    const runs = history.data?.pages.flatMap(page => page.items);

    return (
        <Section title="History">
            {runs === undefined && history.error !== null && !isReplacing(history.error) && (
                <Failure error={history.error} subject="the update history" retry={history.refetch} />
            )}
            {runs === undefined && history.error === null && <Pending rows={2} />}
            {runs !== undefined && runs.length === 0 && <p className="py-2 text-ink-mute">Nothing has been updated.</p>}
            {runs !== undefined && runs.length > 0 && (
                <Ledger label="Update history" columns={["Update", "State", "Covered", "Started by", "Created"]}>
                    {runs.map(run => (
                        <tr key={run.id}>
                            <Cell>
                                <Link
                                    to="/$workspace/updates/$runId"
                                    params={{workspace: slug, runId: run.id}}
                                    className="font-medium underline-offset-3 hover:underline"
                                >
                                    {run.fromVersion} to {run.toVersion}
                                </Link>
                                {run.message !== undefined && <p className="text-note text-ink-mute">{run.message}</p>}
                            </Cell>
                            <Cell label="State">
                                <Status tone={RUN_STATES[run.state].tone}>{RUN_STATES[run.state].text}</Status>
                            </Cell>
                            <Cell label="Covered">{SELECTIONS[run.selection]}</Cell>
                            <Cell label="Started by">
                                {run.automatic ? "Automatic policy" : run.author?.name ?? "Unknown"}
                            </Cell>
                            <Cell label="Created"><Moment at={run.createdAt} /></Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            <More query={history} />
        </Section>
    );
}
