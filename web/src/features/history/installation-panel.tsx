import {useQuery} from "@tanstack/react-query";
import type {ReactElement, ReactNode} from "react";

import {auditHealthQuery, auditKeyQuery} from "@/api/queries";
import {Copy} from "@/ui/copy";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";

import {DeliverySection} from "./delivery-section";
import {IntegrityPanel} from "./integrity-panel";
import {RecordList} from "./record-list";

const HEALTH_PERIOD = 30_000;

/** Auditing across the whole installation, which only its administrators may see. */
export function InstallationPanel(): ReactElement {
    return (
        <>
            <HealthSection />
            <IntegrityPanel chain={undefined} />
            <KeySection />
            <DeliverySection chain={undefined} />
            <Section
                title="Installation records"
                note="Actions that belong to no workspace, such as signing in. Each workspace keeps its own records."
            >
                <div className="mt-3"><RecordList chain={undefined} /></div>
            </Section>
        </>
    );
}

interface MeasureProps {
    readonly label: string;
    /** Whether the value needs a person. */
    readonly alarming?: boolean;
    readonly children: ReactNode;
}

function Measure({label, alarming = false, children}: MeasureProps): ReactElement {
    return (
        <div className="grid gap-x-6 border-b border-rule py-2 sm:grid-cols-[22rem_minmax(0,1fr)]">
            <dt className="text-ink-soft">{label}</dt>
            <dd className={alarming ? "font-semibold text-warn" : ""}>{children}</dd>
        </div>
    );
}

function HealthSection(): ReactElement {
    const {data, error, refetch} = useQuery({...auditHealthQuery, refetchInterval: HEALTH_PERIOD});

    if (error !== null) {
        return <Section title="Health"><Failure error={error} subject="audit health" retry={refetch} /></Section>;
    }

    if (data === undefined) {
        return <Section title="Health"><Pending rows={5} /></Section>;
    }

    const {healthy, pendingRecords, sealingLagSeconds, brokenChains, verificationFailures, lostRefusals} = data;

    return (
        <Section title="Health" note="Covers every workspace. Counts of failures start again when the server restarts.">
            <p role="status" className="py-2 text-lead font-semibold">
                <Status tone={healthy ? "settled" : "failed"}>
                    {healthy ? "Auditing works" : "Auditing needs attention"}
                </Status>
            </p>
            <dl className="border-t border-edge">
                <Measure label="Broken logs" alarming={brokenChains > 0}>{brokenChains}</Measure>
                <Measure label="Failed checks since the server started" alarming={verificationFailures > 0}>
                    {verificationFailures}
                </Measure>
                <Measure label="Refusals that could not be recorded" alarming={lostRefusals > 0}>
                    {lostRefusals}
                </Measure>
                <Measure label="Records waiting to be sealed">{pendingRecords}</Measure>
                <Measure label="Longest wait to be sealed" alarming={sealingLagSeconds >= 60}>
                    {Math.round(sealingLagSeconds)} s
                </Measure>
            </dl>
        </Section>
    );
}

function KeySection(): ReactElement {
    const {data, error, refetch} = useQuery(auditKeyQuery);

    return (
        <Section
            title="Public key"
            note="Checks an exported file without access to Runtime. Keep it apart from the files it checks."
        >
            {error !== null && <Failure error={error} subject="the public key" retry={refetch} />}
            {data === undefined && error === null && <Pending rows={1} />}
            {data !== undefined && (
                <p className="flex flex-wrap items-center gap-x-3 gap-y-1">
                    <code className="font-mono text-code break-all">{data.publicKey}</code>
                    <Copy value={data.publicKey} label="Copy the public key" />
                    <span className="text-ink-mute">
                        {data.algorithm}, key <code className="font-mono text-code">{data.keyId}</code>
                    </span>
                </p>
            )}
        </Section>
    );
}
