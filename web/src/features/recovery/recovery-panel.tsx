import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {formatBytes} from "@/features/configuration/layers";
import {Fact, Notices} from "@/features/updates/update-parts";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {Cell, Ledger, More} from "@/ui/ledger";
import {formatExact, Moment} from "@/ui/moment";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

import {historyQuery, overviewQuery} from "./recovery-queries";
import {CAUSES, isActive, MODES, PLACES, STATES} from "./recovery-state";
import {SettingsDialog} from "./settings-dialog";

type Overview = Schema<"RecoveryOverview">;

/** Backups of the control plane itself. Those of instances belong to their workspace. */
export function RecoveryPanel(): ReactElement {
    const {data, error, refetch} = useQuery(overviewQuery);

    if (data === undefined) {
        return error === null ? <Pending /> : <Failure error={error} subject="the backups" retry={refetch} />;
    }

    return (
        <>
            <p className="mb-6 max-w-2xl text-ink-soft">
                These backups hold what Runtime needs to start again on a new server: its database, settings, encryption
                keys, extensions, and stored assets. The data of your instances is backed up separately in each
                workspace.
            </p>
            <ScheduleSection overview={data} />
            <DestinationSection destinations={data.destinations} />
            <KeySection overview={data} />
            <HistorySection />
        </>
    );
}

function ScheduleSection({overview}: {readonly overview: Overview}): ReactElement {
    const client = useQueryClient();
    const announce = useToast();
    const [editing, setEditing] = useState(false);
    const {settings, recipients, destinations, notices} = overview;

    const start = useMutation({
        mutationFn: () => unwrap(api.POST("/recovery/backups")),
        onSuccess: () => announce("Backup started"),
        onSettled: () => client.invalidateQueries({queryKey: ["recovery"]}),
    });

    const places = destinations.filter(({name}) => name !== "external");
    const startable: boolean = recipients.length > 0 && places.some(({lastRun}) => !isActive(lastRun));

    return (
        <Section
            title="Backups of Runtime"
            actions={(
                <>
                    <Button onClick={() => setEditing(true)}>Change settings</Button>
                    {startable && (
                        <Button tone="primary" busy={start.isPending} onClick={() => start.mutate()}>
                            Back up now
                        </Button>
                    )}
                </>
            )}
        >
            <div className="mb-3 grid gap-2 empty:hidden">
                <Refusal error={start.error} />
                <Notices items={notices} />
            </div>
            <dl className="border-t border-edge">
                <Fact label="Backups">{MODES[settings.mode]}</Fact>
                {settings.mode === "managed" && (
                    <>
                        <Fact label="Schedule">
                            <code className="font-mono text-code">{settings.schedule}</code> in {settings.timeZone}
                            {settings.nextRunAt !== undefined && (
                                <span className="block text-ink-mute">Next on {formatExact(settings.nextRunAt)}</span>
                            )}
                        </Fact>
                        <Fact label="Kept at each destination">{settings.keep}</Fact>
                    </>
                )}
                {settings.mode !== "disabled" && (
                    <Fact label="Overdue after">{settings.overdueHours} hours without a success</Fact>
                )}
                {settings.changedAt !== undefined && (
                    <Fact label="Last changed">
                        {formatExact(settings.changedAt)}
                        {settings.changedBy !== undefined && ` by ${settings.changedBy.name}`}
                    </Fact>
                )}
            </dl>
            {editing && <SettingsDialog settings={settings} onClose={() => setEditing(false)} />}
        </Section>
    );
}

interface DestinationProps {
    readonly destinations: Overview["destinations"];
}

function DestinationSection({destinations}: DestinationProps): ReactElement {
    return (
        <Section title="Destinations" note="The operator of the server sets them in its environment.">
            {destinations.length === 0 && <p className="py-2 text-ink-mute">The server has no destination.</p>}
            {destinations.length > 0 && (
                <Ledger label="Destinations" columns={["Destination", "Last success", "Last attempt"]}>
                    {destinations.map(({name, location, lastSuccessAt, lastRun}) => (
                        <tr key={name}>
                            <Cell>
                                <span className="font-medium">{PLACES[name]}</span>
                                <p className="break-all text-note text-ink-mute">{location}</p>
                            </Cell>
                            <Cell label="Last success">
                                {lastSuccessAt === undefined ? "Never" : <Moment at={lastSuccessAt} />}
                            </Cell>
                            <Cell label="Last attempt">
                                {lastRun === undefined ? "None" : (
                                    <Status tone={STATES[lastRun.state].tone}>{STATES[lastRun.state].text}</Status>
                                )}
                            </Cell>
                        </tr>
                    ))}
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

function HistorySection(): ReactElement {
    const history = useInfiniteQuery(historyQuery);
    const runs = history.data?.pages.flatMap(page => page.items);

    return (
        <Section title="History">
            {runs === undefined && history.error !== null && (
                <Failure error={history.error} subject="the backup history" retry={history.refetch} />
            )}
            {runs === undefined && history.error === null && <Pending rows={2} />}
            {runs !== undefined && runs.length === 0 && <p className="py-2 text-ink-mute">Nothing was backed up yet.</p>}
            {runs !== undefined && runs.length > 0 && (
                <Ledger label="Backup history" columns={["Destination", "State", "Size", "Started by", "Created"]}>
                    {runs.map(run => (
                        <tr key={run.id}>
                            <Cell>
                                <span className="font-medium">{PLACES[run.destination]}</span>
                                {(run.backupId ?? run.reference) !== undefined && (
                                    <p className="break-all font-mono text-note text-ink-mute">
                                        {run.backupId ?? run.reference}
                                    </p>
                                )}
                            </Cell>
                            <Cell label="State">
                                <Status tone={STATES[run.state].tone}>{STATES[run.state].text}</Status>
                                {run.message !== undefined && <p className="text-note text-ink-mute">{run.message}</p>}
                            </Cell>
                            <Cell label="Size">
                                {run.totalBytes === undefined ? "Unknown" : formatBytes(run.totalBytes)}
                                {run.sentBytes !== undefined && (
                                    <p className="text-note text-ink-mute">{formatBytes(run.sentBytes)} transferred</p>
                                )}
                            </Cell>
                            <Cell label="Started by">
                                {run.cause === "schedule"
                                    ? CAUSES.schedule
                                    : `${run.author.name}, ${CAUSES[run.cause]}`}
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
