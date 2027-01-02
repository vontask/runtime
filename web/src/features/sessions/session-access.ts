import {useQuery} from "@tanstack/react-query";

import type {Schema} from "@/api/client";
import {agentsQuery, manifestQuery, targetsQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";

type Instance = Schema<"Instance">;

export type SessionView = "overview" | "console" | "files" | "loop" | "activity" | "settings";

/** What the reader's roles allow for one instance. */
export interface SessionAccess {
    readonly views: readonly SessionView[];
    readonly command: boolean;
    readonly write: boolean;
    /** Allows changes to files that the active release owns, together with `write`. */
    readonly configure: boolean;
    readonly reveal: boolean;
}

export function resolveAccess(can: Workspace["can"], instance: Instance): SessionAccess {
    const {id: instanceId, applicationId, environmentId} = instance;
    const place = {scopeId: applicationId, environmentId, instanceId};

    return {
        views: [
            "overview",
            ...(can("console.read", place) ? ["console" as const] : []),
            ...(can("file.read", place) ? ["files" as const] : []),
            // Records belong to the application. A grant on the instance alone does not reach them.
            ...(can("audit.read", {scopeId: applicationId, environmentId}) ? ["activity" as const] : []),
            "settings",
        ],
        command: can("console.write", place),
        write: can("file.write", place),
        configure: can("config.write", place),
        reveal: can("secret.reveal", place),
    };
}

export interface SessionTerms {
    /** What the running release asks for. Undefined while loading, without a release, or without access to it. */
    readonly workload: Schema<"Workload"> | undefined;
    readonly pending: boolean;
    readonly error: Error | null;
    readonly retry: () => unknown;
    readonly readable: boolean;
}

/** The release that runs decides what holds. One that is still being deployed enforces nothing yet. */
export function useTerms({applicationId, environmentId, desired, observed}: Instance): SessionTerms {
    const {id, can} = useWorkspace();
    const readable: boolean = can("release.read", {scopeId: applicationId, environmentId});
    const releaseId: string | undefined = observed.releaseId ?? desired.releaseId;
    const enabled: boolean = readable && releaseId !== undefined;
    const {data, error, refetch} = useQuery({...manifestQuery(id, releaseId ?? ""), enabled});

    return {workload: data?.workload, pending: enabled && data === undefined, error, retry: refetch, readable};
}

export interface SessionProvider {
    readonly name: string;
    readonly capabilities: ReadonlySet<string>;
}

/** Undefined while it is unknown, which includes a reader who may not see agents. The agent then has the last word. */
export function useProvider(instance: Instance): SessionProvider | undefined {
    const {id, holds} = useWorkspace();
    const {agentId, applicationId, environmentId} = instance;
    const targets = useQuery(targetsQuery(id, {applicationId, environmentId}));
    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const name: string | undefined = targets.data?.[0]?.provider;
    const agent = agents.data?.find(item => item.id === agentId);
    const provider = agent?.providers.find(item => item.name === name);

    return provider === undefined
        ? undefined
        : {name: provider.name, capabilities: new Set(provider.capabilities)};
}

const PROVIDERS: Readonly<Record<string, string>> = {
    docker: "Docker",
    podman: "Podman",
    pterodactyl: "Pterodactyl",
    pelican: "Pelican",
};

/** A provider as people write it. One that is not known here keeps its own name. */
export function nameProvider(provider: string): string {
    return PROVIDERS[provider] ?? provider;
}
