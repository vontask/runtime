import {useQuery} from "@tanstack/react-query";

import type {Schema} from "@/api/client";
import {agentsQuery, targetsQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";

type Instance = Schema<"Instance">;

export type SessionView = "overview" | "console" | "files";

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
    const place = {scopeId: instance.applicationId, environmentId: instance.environmentId};

    return {
        views: [
            "overview",
            ...(can("console.read", place) ? ["console" as const] : []),
            ...(can("file.read", place) ? ["files" as const] : []),
        ],
        command: can("console.write", place),
        write: can("file.write", place),
        configure: can("config.write", place),
        reveal: can("secret.reveal", place),
    };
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
