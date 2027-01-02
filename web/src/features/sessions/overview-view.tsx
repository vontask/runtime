import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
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
    quarantine: "quarantine the instance",
    shutdown: "shut the instance down",
};

function Deviations({instance: {deviation, unenforced}}: {readonly instance: Instance}): ReactElement {
    const {slug} = useWorkspace();

    return (
        <>
            {deviation !== undefined && (
                <Callout tone="warning">
                    The agent finished{" "}
                    <Link
                        to="/$workspace/operations/$operationId"
                        params={{workspace: slug, operationId: deviation.operationId}}
                        search={previous => ({env: previous.env})}
                        className="underline underline-offset-3"
                    >
                        an operation
                    </Link>{" "}
                    without contact, after Runtime had {deviation.state === "failed" ? "given it up" : "cancelled it"}.
                    The instance therefore runs <ReleaseName releaseId={deviation.releaseId} /> instead of the
                    configured release. Deploy the release that you want in order to settle this.
                </Callout>
            )}
            {unenforced !== undefined && (
                <Callout tone="warning">
                    The live change policy asks Runtime to {ACTIONS[unenforced.action]} when files have differed for too
                    long. Runtime cannot do that here, because {nameProvider(unenforced.provider)} does not
                    support {unenforced.missing.join(" and ")}.
                </Callout>
            )}
        </>
    );
}
