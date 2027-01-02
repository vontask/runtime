import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {formatExact} from "@/ui/moment";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";

import {Fact, ReloadOffer, Remedy, Replacing} from "./update-parts";
import {resultsQuery, runQuery, stepsQuery} from "./update-queries";
import {
    hasEnded,
    isReplacing,
    RESULT_STATES,
    RUN_STATES,
    runControls,
    SELECTIONS,
    STAGES,
    titled,
    wasReplacedSince,
} from "./update-state";

type Run = Schema<"UpdateRun">;
type Action = "pause" | "resume" | "cancel";

export function RunPage(): ReactElement {
    const {slug, principal} = useWorkspace();
    const {runId = ""} = useParams({strict: false});
    const administrator: boolean = principal.user?.administrator === true;
    const {data, error, refetch} = useQuery({...runQuery(runId), enabled: administrator});

    if (!administrator) {
        return (
            <Page title="Update">
                <p className="text-ink-soft">Only administrators of the installation can see updates.</p>
            </Page>
        );
    }

    if (data === undefined) {
        return (
            <Page title="Update">
                {isReplacing(error) && <Replacing />}
                {error !== null && !isReplacing(error) && (
                    <Failure error={error} subject="this update" retry={refetch} />
                )}
                {error === null && <Pending />}
            </Page>
        );
    }

    return (
        <Page
            title={`Update to ${data.toVersion}`}
            trail={(
                <Link to="/$workspace/settings/$section" params={{workspace: slug, section: "updates"}}>
                    Updates
                </Link>
            )}
            summary="Managed applications keep running while Runtime is updated."
        >
            <ReloadOffer replaced={wasReplacedSince(data, performance.timeOrigin)} />
            {isReplacing(error) && <div className="mb-6"><Replacing /></div>}
            <Progress run={data} />
        </Page>
    );
}

function Progress({run}: {readonly run: Run}): ReactElement {
    const {state, server, agents} = run;
    const live: boolean = !hasEnded(state);

    return (
        <>
            <Controls run={run} />
            <dl className="border-t border-edge">
                <Fact label="State">
                    <span className="mr-3">
                        <Status tone={RUN_STATES[state].tone}>{RUN_STATES[state].text}</Status>
                    </span>
                    {live && <span className="text-ink-soft">{STAGES[run.stage]}</span>}
                </Fact>
                <Fact label="Versions">{run.fromVersion} to {run.toVersion}</Fact>
                <Fact label="Covered">{SELECTIONS[run.selection]}</Fact>
                <Fact label="Started by">
                    {run.automatic ? "Automatic policy" : run.author?.name ?? "Unknown"}
                    {run.reason !== undefined && <span className="block text-ink-soft">{run.reason}</span>}
                </Fact>
                <Fact label="Database backup">
                    {run.snapshot === "automatic" ? "Copied by Runtime" : "External, restored by a person"}
                </Fact>
                {run.startsAt !== undefined && state === "waiting" && (
                    <Fact label="Starts">{formatExact(run.startsAt)}</Fact>
                )}
                {run.message !== undefined && <Fact label="Reason for the state">{run.message}</Fact>}
            </dl>
            {state === "stopped" && (
                <div className="mt-3">
                    <Callout tone="warning">
                        The run has stopped, and nothing more begins until somebody resumes or cancels it.
                    </Callout>
                </div>
            )}
            {run.remedy !== undefined && <div className="mt-4"><Remedy remedy={run.remedy} /></div>}
            {server !== undefined && (
                <Section title="Runtime server">
                    <Status tone={RESULT_STATES[server.state].tone}>{RESULT_STATES[server.state].text}</Status>
                    {server.state === "restored" && (
                        <p className="text-ink-soft">The update failed. The previous version is running.</p>
                    )}
                    {server.message !== undefined && <p className="text-ink-soft">{server.message}</p>}
                    {server.remedy !== undefined && <div className="mt-2"><Remedy remedy={server.remedy} /></div>}
                </Section>
            )}
            <Agents runId={run.id} live={live} counts={agents} />
            <Steps runId={run.id} live={live} />
        </>
    );
}

function Controls({run}: {readonly run: Run}): ReactElement | null {
    const client = useQueryClient();
    const [retrying, setRetrying] = useState(false);
    const [cancelling, setCancelling] = useState(false);
    const controls = runControls(run.state);

    const change = useMutation({
        mutationFn: (action: Action) => {
            const params = {path: {runId: run.id}};

            switch (action) {
                case "pause":
                    return unwrap(api.POST("/updates/runs/{runId}/pause", {params}));
                case "resume":
                    return unwrap(api.POST("/updates/runs/{runId}/resume", {params, body: {retryFailed: retrying}}));
                case "cancel":
                    return unwrap(api.POST("/updates/runs/{runId}/cancel", {params}));
            }
        },
        onSuccess: result => {
            setCancelling(false);
            client.setQueryData(runQuery(run.id).queryKey, result);
        },
        onSettled: () => client.invalidateQueries({queryKey: ["updates"]}),
    });

    if (!controls.cancel) {
        return null;
    }

    return (
        <div className="mb-4 grid gap-2">
            <div className="flex flex-wrap items-center gap-2">
                {controls.resume && (
                    <Button tone="primary" busy={change.isPending} onClick={() => change.mutate("resume")}>
                        Resume
                    </Button>
                )}
                {controls.pause && (
                    <Button busy={change.isPending} onClick={() => change.mutate("pause")}>Pause</Button>
                )}
                <Button tone="danger" busy={change.isPending} onClick={() => setCancelling(true)}>
                    Cancel update
                </Button>
                {controls.resume && run.agents.failed + run.agents.restored > 0 && (
                    <Checkbox label="Try failed machines again" checked={retrying} onChange={setRetrying} />
                )}
            </div>
            <p className="text-note text-ink-mute">
                Pausing or cancelling lets replacements that have begun finish. Updated components keep the new version.
            </p>
            {!cancelling && <Refusal error={change.error} />}
            {cancelling && (
                <Dialog open title={`Cancel the update to ${run.toVersion}?`} onClose={() => setCancelling(false)}>
                    <Form
                        action="Cancel the update"
                        dismissal="Keep updating"
                        tone="danger"
                        busy={change.isPending}
                        error={change.error}
                        onSubmit={() => change.mutate("cancel")}
                        onCancel={() => setCancelling(false)}
                    >
                        <p>
                            Replacements that have begun still finish. Components already updated keep the new version.
                        </p>
                    </Form>
                </Dialog>
            )}
        </div>
    );
}

interface AgentsProps {
    readonly runId: string;
    readonly live: boolean;
    readonly counts: Schema<"UpdateResultCounts">;
}

function Agents({runId, live, counts}: AgentsProps): ReactElement | null {
    const {data, error, refetch} = useQuery(resultsQuery(runId, live));

    if (counts.total === 0) {
        return null;
    }

    return (
        <Section
            title="Machines"
            note={`${counts.succeeded} updated, ${counts.running} updating, ${counts.pending} waiting, `
                + `${counts.failed + counts.restored} failed, ${counts.skipped} skipped, of ${counts.total}.`}
        >
            {data === undefined && error !== null && !isReplacing(error) && (
                <Failure error={error} subject="the machine results" retry={refetch} />
            )}
            {data === undefined && error === null && <Pending rows={3} />}
            {data !== undefined && (
                <Ledger label="Machine results" columns={["Machine", "Result", "Detail"]}>
                    {data.map(result => (
                        <tr key={result.agentId}>
                            <Cell><span className="font-medium">{result.name ?? result.agentId}</span></Cell>
                            <Cell label="Result">
                                <Status tone={RESULT_STATES[result.state].tone}>
                                    {RESULT_STATES[result.state].text}
                                </Status>
                                {result.state === "running" && result.stage !== undefined && (
                                    <p className="text-note text-ink-mute">{STAGES[result.stage]}</p>
                                )}
                            </Cell>
                            <Cell label="Detail">
                                {result.message}
                                {result.remedy !== undefined && <Remedy remedy={result.remedy} />}
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
        </Section>
    );
}

function Steps({runId, live}: {readonly runId: string; readonly live: boolean}): ReactElement {
    const {data, error, refetch} = useQuery(stepsQuery(runId, live));

    return (
        <Section title="Steps" note="Recorded by each updater, including while the server was restarting.">
            {data === undefined && error !== null && !isReplacing(error) && (
                <Failure error={error} subject="the steps" retry={refetch} />
            )}
            {data === undefined && error === null && <Pending rows={3} />}
            {data !== undefined && data.length === 0 && <p className="py-2 text-ink-mute">No step is recorded yet.</p>}
            {data !== undefined && data.length > 0 && (
                <ol className="border-t border-edge">
                    {data.map(step => (
                        <li key={step.id} className="flex flex-wrap items-baseline gap-x-3 border-b border-rule py-2">
                            <span className="text-note text-ink-mute">{formatExact(step.at)}</span>
                            <span className="font-medium">
                                {step.component === "server" ? "Runtime server" : "Machine"}: {STAGES[step.stage]}
                            </span>
                            <Status tone={step.outcome === "failed" ? "failed" : "settled"}>
                                {titled(step.outcome)}
                            </Status>
                            <span className="min-w-0 basis-full text-ink-soft">{step.message}</span>
                        </li>
                    ))}
                </ol>
            )}
        </Section>
    );
}
