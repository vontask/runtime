import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useEffect, useRef, useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {fileJobsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {FileStrip} from "@/features/files/file-strip";
import {ProgressBar} from "@/features/transfers/transfer-parts";
import {Button} from "@/ui/button";
import {Moment} from "@/ui/moment";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {describeStage, explainEnd, isNotable, isWorking, measureJob, titleJob, type FileJob} from "./file-job";
import type {SessionAccess} from "./session-access";
import {explainSession} from "./session-text";

const WORKING_PERIOD = 1000;

/** Somebody else may start a job, or the same person on another device. */
const IDLE_PERIOD = 10_000;

/** A reader who returns or reloads still sees how a long job ended. */
const RECENT_PERIOD = 3_600_000;

interface ListProps {
    readonly instanceId: string;
    readonly access: SessionAccess;
}

/** Shows the jobs that work on the files, long ones that ended recently, and on request all that are known. */
export function JobList({instanceId, access}: ListProps): ReactElement | null {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const [earlier, setEarlierShown] = useState(false);
    const [since, setSince] = useState(() => Date.now() - RECENT_PERIOD);
    const working = useRef<ReadonlySet<string>>(new Set());

    const {data} = useQuery({
        ...fileJobsQuery(id, instanceId),
        refetchInterval: ({state: {data: known}}) => known?.items.some(isWorking) === true
            ? WORKING_PERIOD
            : IDLE_PERIOD,
    });

    useEffect(() => {
        if (data === undefined) {
            return;
        }

        const current: ReadonlySet<string> = new Set(data.items.filter(isWorking).map(job => job.id));
        const ended: boolean = [...working.current].some(job => !current.has(job));

        working.current = current;

        if (ended) {
            void client.invalidateQueries({queryKey: ["live", id, instanceId, "listing"]});
        }
    }, [data, client, id, instanceId]);

    const jobs: readonly FileJob[] = data?.items ?? [];

    if (jobs.length === 0) {
        return null;
    }

    const items: readonly FileJob[] = jobs.filter(job => earlier || isWorking(job) || isNotable(job, since));
    const active: number = items.filter(isWorking).length;
    const hidden: number = jobs.length - items.length;

    const toggle: ReactElement | null = earlier || hidden > 0
        ? (
            <Button small tone="quiet" aria-expanded={earlier} onClick={() => setEarlierShown(!earlier)}>
                {earlier ? "Hide earlier file jobs" : "Show earlier file jobs"}
            </Button>
        )
        : null;

    if (items.length === 0) {
        return <div className="mb-3">{toggle}</div>;
    }

    return (
        <FileStrip
            label="File jobs"
            summary={summarise(active, items.filter(({state}) => state === "failed").length)}
            urgent={earlier}
            actions={!earlier && active < items.length && (
                <Button small tone="quiet" onClick={() => setSince(Date.now())}>Clear finished</Button>
            )}
        >
            <ul className="divide-y divide-rule">
                {items.map(job => (
                    <li key={job.id} className="py-2"><JobRow job={job} access={access} /></li>
                ))}
            </ul>
            {toggle}
        </FileStrip>
    );
}

function summarise(active: number, failed: number): string {
    const outcome: string = failed === 0 ? "" : ` ${failed} failed.`;

    if (active === 0) {
        return `No file job is running.${outcome}`;
    }

    return active === 1
        ? `1 file job is running. It goes on when you leave this page.${outcome}`
        : `${active} file jobs are running. They go on when you leave this page.${outcome}`;
}

interface RowProps {
    readonly job: FileJob;
    readonly access: SessionAccess;
}

function JobRow({job, access}: RowProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const title: string = titleJob(job);
    const working: boolean = isWorking(job);
    const reason: string | undefined = explainEnd(job);
    const [tone, label] = describeStage(job);
    const {text, done, size} = measureJob(job);

    const cancel = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/file-jobs/{fileJobId}/cancel", {
            params: {path: {workspaceId: id, fileJobId: job.id}},
        })),
        onError: error => {
            const failure = explainSession(error);

            announce(`${title}: ${failure.title}. ${failure.detail}`, true);
        },
        onSettled: () => client.invalidateQueries({queryKey: ["live", id, job.instanceId, "jobs"]}),
    });

    return (
        <>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <span className="min-w-0 flex-1 basis-40">
                    <span className="break-all">{title}</span>
                    {job.volume !== undefined && (
                        <span className="ml-2 text-note break-all text-ink-mute">in the volume {job.volume}</span>
                    )}
                    <span className="block text-note text-ink-mute">
                        {job.author.name}, <Moment at={job.createdAt} />
                    </span>
                </span>
                <Status tone={tone}>{label}</Status>
                {(job.items > 0 || job.bytes > 0) && <span className="text-note text-ink-mute">{text}</span>}
                {working && access.write && !job.cancelling && (
                    <Button
                        small
                        tone="quiet"
                        aria-label={`Cancel: ${title}`}
                        busy={cancel.isPending}
                        onClick={() => cancel.mutate()}
                    >
                        Cancel
                    </Button>
                )}
            </div>
            {working && <ProgressBar label={`Progress: ${title}`} done={done} size={size} />}
            {reason !== undefined && <p className="mt-1 max-w-prose text-ink-soft">{reason}</p>}
        </>
    );
}
