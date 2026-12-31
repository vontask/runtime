import {useInfiniteQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {liveChangesQuery, loopTargetsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";

import {LiveStatus} from "./live-status";
import type {LiveApplication} from "./live-text";
import {groupChanges} from "./loop-actions";
import {DECISION_STATES, MODES, type LoopTarget} from "./loop-text";
import {useConcerned} from "./loop-use";
import {ReleaseDialog} from "./release-dialog";
import {Freshness, StateCounts} from "./target-list";

interface SummaryProps {
    readonly node: ScopeNode;
    readonly environmentId: string;
    /** Undefined where the policy leaves deployments to people. */
    readonly live: LiveApplication | undefined;
}

/** What Loop does with one application in one environment, where a policy covers it. */
export function LoopSummary({node, environmentId, live}: SummaryProps): ReactElement | null {
    const {id, can} = useWorkspace();
    const [releasing, setReleaseOpen] = useState(false);
    const {scope} = node;
    const enabled: boolean = useConcerned({node, environmentId});
    const {data} = useInfiniteQuery({...loopTargetsQuery(id, {scopeId: scope.id, environmentId}), enabled});
    const target: LoopTarget | undefined = data?.pages[0]?.items[0];

    if (!enabled || target === undefined) {
        return null;
    }

    const {suspension, mode} = target;

    return (
        <Section title="Live changes" note="How Loop treats files that change on running instances.">
            <dl className="border-t border-edge">
                <SummaryRow label="When a file changes">
                    {suspension === undefined
                        ? <>{MODES[mode].label}. <span className="text-ink-soft">{MODES[mode].detail}</span></>
                        : (
                            <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
                                <Status tone="failed">Suspended. {suspension.message}</Status>
                                {can("config.publish", {scopeId: scope.id, environmentId}) && (
                                    <Button small onClick={() => setReleaseOpen(true)}>End suspension</Button>
                                )}
                            </span>
                        )}
                </SummaryRow>
                {live !== undefined && (
                    <SummaryRow label="Published changes">
                        <LiveStatus live={live} applicationId={scope.id} environmentId={environmentId} />
                    </SummaryRow>
                )}
                <SummaryRow label="Undecided"><StateCounts target={target} /></SummaryRow>
                <SummaryRow label="Agents"><Freshness target={target} /></SummaryRow>
            </dl>
            {releasing && <ReleaseDialog targets={[target]} onClose={() => setReleaseOpen(false)} />}
        </Section>
    );
}

interface RowProps {
    readonly label: string;
    readonly children: ReactNode;
}

function SummaryRow({label, children}: RowProps): ReactElement {
    return (
        <div className="grid gap-x-6 border-b border-rule py-2 sm:grid-cols-[12rem_minmax(0,1fr)]">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="min-w-0">{children}</dd>
        </div>
    );
}

/** Says on the page of an instance that files differ from the release, which its health does not show. */
export function InstanceDeviation({instance}: {readonly instance: Schema<"Instance">}): ReactElement | null {
    const {id, slug, findScope} = useWorkspace();
    const {id: instanceId, applicationId, environmentId} = instance;
    const enabled: boolean = useConcerned({node: findScope(applicationId), environmentId, instanceId});
    const {data} = useInfiniteQuery({...liveChangesQuery(id, {instanceId, state: DECISION_STATES}), enabled});
    const [first] = data?.pages ?? [];
    const count: number = groupChanges(first?.items ?? []).length;

    if (!enabled || count === 0) {
        return null;
    }

    return (
        <Link
            to="/$workspace/instances/$instanceId/$view"
            params={{workspace: slug, instanceId, view: "loop"}}
            search={previous => ({env: previous.env})}
            className="decoration-edge underline-offset-3 hover:underline"
        >
            <Status tone="waiting">
                {countNoun(count, "live change")}
                {first?.nextCursor !== undefined && " or more"} to decide
            </Status>
        </Link>
    );
}
