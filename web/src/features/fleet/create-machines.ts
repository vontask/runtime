import type {Schema} from "@/api/client";

type Agent = Schema<"Agent">;

/** Every label that a machine carries, as `name=value`, in the order of the alphabet. */
export function listLabels(agents: readonly Agent[]): readonly string[] {
    const pairs: readonly string[] = agents.filter(({state}) => state !== "revoked")
        .flatMap(({labels}) => Object.entries(labels).map(([key, value]) => `${key}=${value}`));

    return [...new Set(pairs)].sort();
}

/** The machines that could take a new instance now, except that only the server knows whether there is room. */
export function findMachines(
    agents: readonly Agent[],
    provider: string,
    labels: Readonly<Record<string, string>>,
): readonly Agent[] {
    return agents.filter(agent => agent.state === "online"
        && !agent.cordoned
        && agent.providers.some(({name, available}) => name === provider && available)
        && Object.entries(labels).every(([key, value]) => agent.labels[key] === value));
}
