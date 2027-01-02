import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {deploymentsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {describeCrash} from "@/features/configuration/workload-crash";
import {HoldList} from "@/features/fleet/holds";
import {HooksDialog} from "@/features/hooks/hooks-dialog";
import {ReleaseName} from "@/features/releases/release-name";
import {Button} from "@/ui/button";
import {Copy} from "@/ui/copy";
import {Callout} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Pair} from "@/ui/pair";
import {Status} from "@/ui/status";

import {CrashList} from "./crash-list";
import {HookList} from "./hook-list";
import {MetricSection} from "./metric-section";
import {MigrationNotice} from "./migration-section";
import {nameProvider, useProvider, useTerms, type SessionTerms} from "./session-access";
import {UsageSection} from "./usage-section";

type Instance = Schema<"Instance">;

/** What an operator looks for first: what is wrong, how busy it is, and where it can be reached. */
export function OverviewView({instance}: {readonly instance: Instance}): ReactElement {
    const terms: SessionTerms = useTerms(instance);
    const {holds = []} = instance;

    return (
        <>
            <div className="mb-5 grid gap-2 empty:hidden">
                <FailureNotice instance={instance} terms={terms} />
                <Deviations instance={instance} />
                <MigrationNotice instance={instance} />
            </div>
            <div className="grid grid-cols-[minmax(0,1fr)] gap-x-10 gap-y-7 lg:grid-cols-[minmax(0,1fr)_19rem]">
                <div className="min-w-0 max-lg:order-2">
                    {holds.length > 0 && (
                        <Section
                            title="On hold"
                            note="The instance stays stopped, and nothing can change it until the hold is released."
                        >
                            <HoldList
                                target={{
                                    kind: "instance",
                                    id: instance.id,
                                    name: instance.name,
                                    scopeId: instance.applicationId,
                                    environmentId: instance.environmentId,
                                }}
                                holds={holds}
                            />
                        </Section>
                    )}
                    <PendingSection instance={instance} />
                    <UsageSection instance={instance} terms={terms} />
                    <MetricSection instance={instance} />
                    <Section
                        title="Crashes"
                        note={terms.workload === undefined
                            ? undefined
                            : `When the application exits by itself, it is ${describePolicy(terms.workload.crash)}.`}
                    >
                        <CrashList instance={instance} />
                    </Section>
                </div>
                <div className="max-lg:order-1">
                    <PortSection instance={instance} />
                    <DetailSection instance={instance} />
                </div>
            </div>
        </>
    );
}

interface NoticeProps {
    readonly instance: Instance;
    readonly terms: SessionTerms;
}

/** Why the instance does not run, and where to look next. */
function FailureNotice({instance, terms}: NoticeProps): ReactElement | null {
    const {id, slug, holds} = useWorkspace();
    const {applicationId, environmentId, observed: {state, message = ""}} = instance;
    const broken: boolean = state === "failed" || state === "damaged";

    const deployments = useInfiniteQuery({
        ...deploymentsQuery(id, {applicationId, environmentId}),
        enabled: broken && holds("operation.read"),
    });

    const [latest] = deployments.data?.pages[0]?.items ?? [];

    if (!broken) {
        return null;
    }

    return (
        <div role="alert" className="rounded-sm bg-fail-wash px-3 py-2.5">
            <p className="text-fail">
                <Status tone="failed">{state === "failed" ? "The application failed" : "The files are damaged"}</Status>
            </p>
            <p className="mt-1 max-w-3xl break-words">{message === "" ? "The machine gave no reason." : message}</p>
            <p className="mt-1.5 flex flex-wrap gap-x-4 gap-y-1">
                {terms.readable && (
                    <Link
                        to="/$workspace/instances/$instanceId/$view"
                        params={{workspace: slug, instanceId: instance.id, view: "console"}}
                        search={previous => ({env: previous.env})}
                        className={NOTICE_LINK}
                    >
                        Open the console
                    </Link>
                )}
                {latest !== undefined && (
                    <Link
                        to="/$workspace/deployments/$deploymentId"
                        params={{workspace: slug, deploymentId: latest.id}}
                        search={previous => ({env: previous.env})}
                        className={NOTICE_LINK}
                    >
                        Show the last deployment
                    </Link>
                )}
            </p>
        </div>
    );
}

const NOTICE_LINK = "inline-flex min-h-6 items-center font-medium underline decoration-edge underline-offset-3 "
    + "hover:decoration-ink";

/** The policy as part of a sentence. */
function describePolicy(policy: Schema<"CrashPolicy"> | undefined): string {
    const text: string = describeCrash(policy);

    return `${text.charAt(0).toLowerCase()}${text.slice(1)}`;
}

interface FactProps {
    readonly label: string;
    readonly children: ReactNode;
}

function Fact({label, children}: FactProps): ReactElement {
    return (
        <div className="grid grid-cols-[6rem_minmax(0,1fr)] gap-3 border-b border-rule py-1.5">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="min-w-0 break-words">{children}</dd>
        </div>
    );
}

/** What runs here. The place of the instance is already in the heading of the page. */
function DetailSection({instance}: {readonly instance: Instance}): ReactElement {
    const provider = useProvider(instance);
    const {desired, observed, operationId} = instance;

    return (
        <Section title="Details">
            <dl className="border-t border-rule">
                {provider !== undefined && <Fact label="Runs with">{nameProvider(provider.name)}</Fact>}
                <Fact label="Release">
                    <Pair
                        label="Release"
                        wanted={<ReleaseName releaseId={desired.releaseId} />}
                        seen={observed.releaseId === undefined
                            ? "nothing yet"
                            : <ReleaseName releaseId={observed.releaseId} />}
                        equal={desired.releaseId === observed.releaseId}
                        moving={operationId !== undefined}
                    />
                </Fact>
            </dl>
        </Section>
    );
}

/** Where players and other services reach the instance. */
function PortSection({instance: {observed}}: {readonly instance: Instance}): ReactElement {
    if (observed.ports.length === 0) {
        return (
            <Section title="Ports">
                <p className="text-ink-mute">The machine reports no open ports for this instance.</p>
            </Section>
        );
    }

    return (
        <Section title="Ports">
            <ul className="border-t border-rule">
                {observed.ports.map(({name, container, host, address, protocol = "tcp"}) => {
                    const place: string = address === undefined ? String(host) : `${address}:${host}`;

                    return (
                        <li key={name} className="flex items-center gap-2 border-b border-rule py-1.5">
                            <div className="min-w-0 flex-1">
                                {host === undefined
                                    ? <span className="text-ink-mute">Not published</span>
                                    : <code className="font-mono text-code break-all">{place}</code>}
                                <p className="text-note text-ink-mute">
                                    {name}, {container}/{protocol} in the application
                                </p>
                            </div>
                            {host !== undefined && <Copy value={place} label={`Copy the address of ${name}`} />}
                        </li>
                    );
                })}
            </ul>
        </Section>
    );
}

/** Change hooks whose files are on the instance, while the application has not yet been told about them. */
function PendingSection({instance}: {readonly instance: Instance}): ReactElement | null {
    const {can} = useWorkspace();
    const [confirming, setRunOpen] = useState(false);
    const {applicationId, environmentId, observed: {pendingHooks = []}} = instance;

    if (pendingHooks.length === 0) {
        return null;
    }

    const controllable: boolean = can("instance.control", {
        scopeId: applicationId,
        environmentId,
        instanceId: instance.id,
    });

    return (
        <Section
            title="Waiting hooks"
            note="The changed files are in place, and the application has not been told yet."
            actions={controllable && (
                <Button small icon="run-hooks" onClick={() => setRunOpen(true)}>Run hooks</Button>
            )}
        >
            <HookList hooks={pendingHooks} />
            {confirming && <HooksDialog instance={instance} onClose={() => setRunOpen(false)} />}
        </Section>
    );
}

const ACTIONS: Readonly<Record<Schema<"LoopResponse">, string>> = {
    continue: "keep the instance running",
    escalate: "notify people",
    quarantine: "quarantine the instance, which closes its network ports,",
    shutdown: "shut the instance down",
};

/** What a provider is unable to do, by the capability that it lacks. */
const LACKS: Readonly<Record<string, string>> = {
    lifecycle: "stop an application",
    ports: "close the network ports of an instance",
};

function Deviations({instance: {deviation, unenforced}}: {readonly instance: Instance}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <>
            {deviation !== undefined && (
                <Callout tone="warning">
                    The machine finished{" "}
                    <Link
                        to="/$workspace/operations/$operationId"
                        params={{workspace: slug, operationId: deviation.operationId}}
                        search={previous => ({env: previous.env})}
                        className="underline underline-offset-3"
                    >
                        an operation
                    </Link>{" "}
                    while it was disconnected, after Runtime had{" "}
                    {deviation.state === "failed" ? "recorded it as failed" : "cancelled it"}. The
                    instance therefore runs <ReleaseName releaseId={deviation.releaseId} /> instead of the configured
                    release. Deploy the release that you want in order to settle this.
                </Callout>
            )}
            {unenforced !== undefined && (
                <Callout tone="warning">
                    The live change policy asks Runtime to {ACTIONS[unenforced.action]} if the machine goes too long
                    without a current policy or room to record changes. Runtime cannot do that here, because{" "}
                    {nameProvider(unenforced.provider)} on this machine cannot{" "}
                    {unenforced.missing.map(capability => LACKS[capability] ?? capability).join(" or ")}.
                </Callout>
            )}
        </>
    );
}
