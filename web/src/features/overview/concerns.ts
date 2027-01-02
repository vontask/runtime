import type {Schema} from "@/api/client";
import {assessAgent, assessInstance, needsAttention} from "@/features/fleet/condition";
import type {StatusTone} from "@/ui/status";

type Instance = Schema<"Instance">;

export type ConcernSubject =
    | {readonly kind: "agent"; readonly agentId: string; readonly name: string}
    | {
        readonly kind: "application";
        readonly applicationId: string;
        readonly environmentId: string;
        /** The instances that are concerned, when the concern is about some of them. */
        readonly instanceIds?: readonly string[];
    }
    | {
        readonly kind: "deployment";
        readonly applicationId: string;
        readonly environmentId: string;
        readonly deploymentId: string;
    };

/** One thing a person may have to act on. */
export interface Concern {
    readonly key: string;
    readonly tone: StatusTone;
    readonly title: string;
    readonly detail: string | undefined;
    readonly subject: ConcernSubject;
}

interface Evidence {
    readonly instances: readonly Schema<"Instance">[];
    readonly agents: readonly Schema<"Agent">[];
    readonly demands: readonly Schema<"CapacityDemand">[];
    /** Newest first. */
    readonly deployments: readonly Schema<"Deployment">[];
    readonly names: ReadonlyMap<string, string>;
    /** Where live changes stopped by themselves. */
    readonly suspended: readonly Schema<"LoopTarget">[];
}

const ORDER: readonly StatusTone[] = ["failed", "warning", "unknown"];

function count(quantity: number, noun: string): string {
    return `${quantity} ${noun}${quantity === 1 ? "" : "s"}`;
}

function collectAgents({agents, instances}: Evidence): readonly Concern[] {
    return agents.flatMap(agent => {
        const {tone, label} = assessAgent(agent);

        if (!needsAttention(tone)) {
            return [];
        }

        const affected: number = instances.filter(instance => instance.agentId === agent.id).length;
        const broken = agent.providers.filter(provider => !provider.available);

        const reason: string = agent.state === "online"
            ? broken.map(({name, message}) => `${name}: ${message ?? "unavailable"}`).join(". ")
            : `${count(affected, "instance")} assigned to it may still be running.`;

        return [{
            key: `agent/${agent.id}`,
            tone,
            title: label,
            detail: reason,
            subject: {kind: "agent", agentId: agent.id, name: agent.name},
        }];
    });
}

function collectDemands({demands, names}: Evidence): readonly Concern[] {
    return demands.map(({applicationId, environmentId, instances, reasons}) => ({
        key: `demand/${applicationId}/${environmentId}`,
        tone: "warning",
        title: `No machine can take ${count(instances, "instance")}`,
        detail: reasons.length === 0
            ? "No machine has been added."
            : reasons.slice(0, 3)
                .map(({agentId, message}) => `${names.get(agentId) ?? "A machine"}: ${message}`)
                .join(" "),
        subject: {kind: "application", applicationId, environmentId},
    }));
}

/** Instances with the same problem in one place are one concern, so an outage does not bury everything else. */
function collectInstances({instances, agents}: Evidence): readonly Concern[] {
    const silent = new Set(agents.filter(agent => agent.state !== "online").map(agent => agent.id));
    const groups = new Map<string, {readonly concern: Concern; readonly members: Instance[]}>();

    for (const instance of instances) {
        const {applicationId, environmentId, agentId, observed} = instance;
        const {tone, label} = assessInstance(instance);

        // A silent machine and unmet demand are already reported as their own concerns.
        const covered: boolean = observed.state === "pending"
            || (observed.state === "unknown" && agentId !== undefined && silent.has(agentId));

        if (!needsAttention(tone) || covered) {
            continue;
        }

        const key = `instance/${applicationId}/${environmentId}/${label}`;
        const group = groups.get(key);

        if (group !== undefined) {
            group.members.push(instance);

            continue;
        }

        groups.set(key, {
            members: [instance],
            concern: {
                key,
                tone,
                title: label,
                detail: observed.message,
                subject: {kind: "application", applicationId, environmentId},
            },
        });
    }

    return [...groups.values()].map(({concern, members}) => ({
        ...concern,
        title: `${members.length === 1 ? members[0]?.name : count(members.length, "instance")}: ${concern.title}`,
        subject: {
            kind: "application",
            applicationId: members[0]?.applicationId ?? "",
            environmentId: members[0]?.environmentId ?? "",
            instanceIds: members.map(({id}) => id),
        },
    }));
}

/** Only the newest deployment of each target counts. A later success makes an earlier failure history. */
function collectDeployments({deployments}: Evidence): readonly Concern[] {
    const seen = new Set<string>();

    return deployments.flatMap(({id, applicationId, environmentId, state, message, progress}) => {
        const key = `${applicationId}/${environmentId}`;

        if (seen.has(key)) {
            return [];
        }

        seen.add(key);

        return state === "failed"
            ? [{
                key: `deployment/${id}`,
                tone: "failed",
                title: `Last deployment failed on ${progress.failed} of ${count(progress.total, "instance")}`,
                detail: message,
                subject: {kind: "deployment", applicationId, environmentId, deploymentId: id},
            } satisfies Concern]
            : [];
    });
}

function collectSuspensions({suspended}: Evidence): readonly Concern[] {
    return suspended.map(({applicationId, environmentId, suspension}) => ({
        key: `suspension/${applicationId}/${environmentId}`,
        tone: "warning",
        title: "Live changes are suspended",
        detail: suspension?.message,
        subject: {kind: "application", applicationId, environmentId},
    }));
}

export function collectConcerns(evidence: Evidence): readonly Concern[] {
    return [
        ...collectDeployments(evidence),
        ...collectInstances(evidence),
        ...collectSuspensions(evidence),
        ...collectDemands(evidence),
        ...collectAgents(evidence),
    ].sort((left, right) => ORDER.indexOf(left.tone) - ORDER.indexOf(right.tone));
}
