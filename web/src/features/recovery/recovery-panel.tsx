import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {formatBytes} from "@/features/configuration/layers";
import {Fact, Notices} from "@/features/updates/update-parts";
import {describeCron} from "@/features/workflows/workflow-text";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {DataTable, type Column} from "@/ui/data-table";
import {Select} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {formatExact, Moment} from "@/ui/moment";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {PageActions, PageSummary, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {historyQuery, overviewQuery} from "./recovery-queries";
import {
    assessBackups,
    assessCopy,
    CAUSES,
    describeHours,
    explainNotices,
    isActive,
    MODES,
    PLACES,
    STATES,
} from "./recovery-state";
import {SettingsDialog} from "./settings-dialog";

type Overview = Schema<"RecoveryOverview">;
type Run = Schema<"RecoveryRun">;

/** Backups of the control plane itself. Those of instances belong to their workspace. */
export function RecoveryPanel(): ReactElement {
    const [editing, setEditing] = useState(false);
    const {data, dataUpdatedAt, error, refetch} = useQuery(overviewQuery);

    if (data === undefined) {
        return error === null ? <Pending /> : <Failure error={error} subject="the backups" retry={refetch} />;
    }

    return (
        <>
            <PageSummary>
                Backups of Runtime itself: database, settings, encryption keys, extensions, and stored assets.
                Instance data is backed up in each workspace.
            </PageSummary>
            <StatusSection overview={data} />
            <DestinationSection overview={data} now={dataUpdatedAt} />
            <HistorySection />
            <ScheduleSection overview={data} onEdit={() => setEditing(true)} />
            <KeySection overview={data} />
            {editing && <SettingsDialog settings={data.settings} onClose={() => setEditing(false)} />}
        </>
    );
}

function describeNext({mode, nextRunAt}: Overview["settings"]): string {
    if (mode === "external") {
        return "Made by another tool";
    }

    return mode === "managed" && nextRunAt !== undefined ? formatExact(nextRunAt) : "Not scheduled";
}

function StatusSection({overview}: {readonly overview: Overview}): ReactElement {
    const client = useQueryClient();
    const announce = useToast();
    const {settings, recipients, destinations} = overview;

    const start = useMutation({
        mutationFn: () => unwrap(api.POST("/recovery/backups")),
        onSuccess: () => announce("Backup started"),
        onSettled: () => client.invalidateQueries({queryKey: ["recovery"]}),
    });

    const places = destinations.filter(({name}) => name !== "external");
    const startable: boolean = recipients.length > 0 && places.some(({lastRun}) => !isActive(lastRun));
    const latest: string | undefined = destinations.flatMap(place => place.lastSuccessAt ?? []).toSorted().at(-1);
    const health = assessBackups(overview);

    return (
        <Section title="Status">
            <PageActions>
                {startable && (
                    <Button tone="primary" busy={start.isPending} onClick={() => start.mutate()}>Back up now</Button>
                )}
            </PageActions>
            <div className="mb-3 grid gap-2 empty:hidden">
                <Refusal error={start.error} />
                <Notices items={explainNotices(overview)} />
            </div>
            <dl className="grid gap-px overflow-hidden rounded-sm bg-edge inset-ring inset-ring-edge sm:grid-cols-3">
                <Figure label="Health"><Status tone={health.tone}>{health.text}</Status></Figure>
                <Figure label="Last successful backup">
                    {latest === undefined ? "Never" : <Moment at={latest} />}
                </Figure>
                <Figure label="Next backup">{describeNext(settings)}</Figure>
            </dl>
        </Section>
    );
}

function Figure({label, children}: {readonly label: string; readonly children: ReactNode}): ReactElement {
    return (
        <div className="bg-ground px-3 py-2">
            <dt className="text-note text-ink-mute">{label}</dt>
            <dd className="font-medium">{children}</dd>
        </div>
    );
}

interface ScheduleProps {
    readonly overview: Overview;
    readonly onEdit: () => void;
}

function ScheduleSection({overview: {settings}, onEdit}: ScheduleProps): ReactElement {
    return (
        <Section title="Schedule" actions={<Button small onClick={onEdit}>Change settings</Button>}>
            <dl className="border-t border-edge">
                <Fact label="Backups">{MODES[settings.mode]}</Fact>
                {settings.mode === "managed" && (
                    <>
                        <Fact label="Runs">
                            {describeCron(settings.schedule) ?? (
                                <code className="font-mono text-code">{settings.schedule}</code>
                            )}
                            <span className="text-ink-mute"> ({settings.timeZone})</span>
                        </Fact>
                        <Fact label="Kept at each destination">{settings.keep}</Fact>
                    </>
                )}
                {settings.mode !== "disabled" && (
                    <Fact label="Overdue after">{describeHours(settings.overdueHours)} without a success</Fact>
                )}
                {settings.changedAt !== undefined && (
                    <Fact label="Last changed">
                        {formatExact(settings.changedAt)}
                        {settings.changedBy !== undefined && ` by ${settings.changedBy.name}`}
                    </Fact>
                )}
            </dl>
        </Section>
    );
}

interface DestinationProps {
    readonly overview: Overview;
    /** When the overview was read, against which a copy's age counts. */
    readonly now: number;
}

function DestinationSection({overview: {destinations, settings}, now}: DestinationProps): ReactElement {
    return (
        <Section title="Where the copies are" note="The operator of the server sets destinations in its environment.">
            {destinations.length === 0 && <p className="py-2 text-ink-mute">The server has no destination.</p>}
            {destinations.length > 0 && (
                <Ledger label="Destinations" columns={["Destination", "Health", "Last success"]}>
                    {destinations.map(destination => {
                        const {name, location, lastSuccessAt, lastRun} = destination;
                        const health = assessCopy(destination, settings.overdueHours, now);

                        return (
                            <tr key={name}>
                                <Cell>
                                    <span className="font-medium">{PLACES[name]}</span>
                                    <p className="break-all text-note text-ink-mute">{location}</p>
                                </Cell>
                                <Cell label="Health">
                                    <Status tone={health.tone}>{health.text}</Status>
                                    {lastRun?.message !== undefined && (
                                        <p className="text-note text-ink-mute">{lastRun.message}</p>
                                    )}
                                </Cell>
                                <Cell label="Last success">
                                    {lastSuccessAt === undefined ? "Never" : <Moment at={lastSuccessAt} />}
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
        </Section>
    );
}

function KeySection({overview}: {readonly overview: Overview}): ReactElement {
    const {recipients, signer} = overview;

    return (
        <Section title="Recovery keys">
            <Callout tone="warning">
                Every backup is encrypted for the public keys below. Runtime never has the private keys, so a backup is
                useless once all of them are lost. Keep them in at least two places away from this server.
            </Callout>
            <dl className="mt-3 border-t border-edge">
                <Fact label="Public recovery keys">
                    {recipients.length === 0 && "None"}
                    <div className="grid gap-2">
                        {recipients.map(key => <Snippet key={key} value={key} label="Copy the public key" />)}
                    </div>
                </Fact>
                {signer !== undefined && (
                    <Fact label="Signer">
                        <Snippet value={signer} label="Copy the signer" />
                        <p className="mt-1 text-note text-ink-mute">
                            Keep this key with the private ones. It proves during a recovery that this installation made
                            the backup.
                        </p>
                    </Fact>
                )}
            </dl>
        </Section>
    );
}

function describeCause({cause, author}: Run): string {
    return cause === "schedule" ? CAUSES.schedule : `${author.name}, ${CAUSES[cause]}`;
}

function describeRun(run: Run): string {
    return `${PLACES[run.destination]} backup of ${formatExact(run.createdAt)}`;
}

function matchesRun(run: Run, term: string): boolean {
    const text: string = [
        PLACES[run.destination], STATES[run.state].text, describeCause(run), formatExact(run.createdAt),
        run.backupId, run.reference, run.message,
    ].join(" ");

    return text.toLowerCase().includes(term);
}

const COLUMNS: readonly Column<Run>[] = [
    {
        key: "created",
        label: "Created",
        sort: run => run.createdAt,
        render: run => <Moment at={run.createdAt} />,
    },
    {
        key: "destination",
        label: "Destination",
        sort: run => PLACES[run.destination],
        render: run => (
            <>
                <span className="font-medium">{PLACES[run.destination]}</span>
                {(run.backupId ?? run.reference) !== undefined && (
                    <p className="break-all font-mono text-note text-ink-mute">{run.backupId ?? run.reference}</p>
                )}
            </>
        ),
    },
    {
        key: "state",
        label: "State",
        sort: run => STATES[run.state].text,
        render: run => (
            <>
                <Status tone={STATES[run.state].tone}>{STATES[run.state].text}</Status>
                {run.message !== undefined && <p className="text-note text-ink-mute">{run.message}</p>}
            </>
        ),
    },
    {
        key: "size",
        label: "Size",
        numeric: true,
        sort: run => run.totalBytes,
        render: run => (
            <>
                {run.totalBytes === undefined ? "Unknown" : formatBytes(run.totalBytes)}
                {run.sentBytes !== undefined && (
                    <p className="text-note text-ink-mute">{formatBytes(run.sentBytes)} transferred</p>
                )}
            </>
        ),
    },
    {key: "cause", label: "Started by", above: "lg", sort: describeCause, render: describeCause},
];

function HistorySection(): ReactElement {
    const history = useInfiniteQuery(historyQuery);
    const [search, setSearch] = useState("");
    const [state, setState] = useState<"all" | Run["state"]>("all");
    const runs = history.data?.pages.flatMap(page => page.items);
    const term: string = search.trim().toLowerCase();

    const shown = runs?.filter(run => (state === "all" || run.state === state) && matchesRun(run, term));

    return (
        <Section title="History">
            {shown === undefined && history.error !== null && (
                <Failure error={history.error} subject="the backup history" retry={history.refetch} />
            )}
            {shown === undefined && history.error === null && <Pending rows={2} />}
            {runs?.length === 0 && <p className="py-2 text-ink-mute">Nothing was backed up yet.</p>}
            {runs !== undefined && runs.length > 0 && shown !== undefined && (
                <>
                    <Toolbar label="Filter the backup history">
                        <SearchField label="Search backups" value={search} onChange={setSearch} />
                        <Select
                            aria-label="State"
                            className="max-w-40"
                            value={state}
                            onChange={event => setState(event.target.value as typeof state)}
                        >
                            <option value="all">Every state</option>
                            {Object.entries(STATES).map(([value, {text}]) => (
                                <option key={value} value={value}>{text}</option>
                            ))}
                        </Select>
                        {history.hasNextPage && (
                            <span className="text-note text-ink-mute">Searches the {runs.length} loaded backups.</span>
                        )}
                    </Toolbar>
                    {shown.length === 0 && <p className="py-2 text-ink-mute">No backup matches.</p>}
                    {shown.length > 0 && (
                        <DataTable
                            label="Backup history"
                            rows={shown}
                            columns={COLUMNS}
                            identify={run => run.id}
                            describe={describeRun}
                            order="-created"
                        />
                    )}
                </>
            )}
            <More query={history} />
        </Section>
    );
}
