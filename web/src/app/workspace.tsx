import {useQuery, useQueryClient} from "@tanstack/react-query";
import {useNavigate, useSearch} from "@tanstack/react-router";
import {createContext, use, useCallback, useEffect, useMemo, useState} from "react";

import {rememberWorkspace} from "@/features/extensions/safe-mode";
import type {ReactElement, ReactNode} from "react";

import {
    buildTree,
    checkAccess,
    holdsAnywhere,
    indexAccess,
    type InstanceAccess,
    type Permission,
    type Place,
    type ScopeNode,
    type ScopeTree,
} from "@/api/access";
import {isCode, type Schema} from "@/api/client";
import {followEvents, type FeedState} from "@/api/feed";
import {environmentsQuery, principalQuery, scopesQuery} from "@/api/queries";
import {Failure} from "@/ui/notice";

import {writePreference} from "./preference";

export type Environment = Schema<"Environment">;

export interface Workspace {
    readonly id: string;
    readonly slug: string;
    readonly name: string;
    readonly principal: Schema<"Principal">;
    readonly tree: ScopeTree;
    /** Environments in use, in creation order. */
    readonly environments: readonly Environment[];
    readonly archived: readonly Environment[];
    /** The environment being viewed. Undefined means all of them. */
    readonly environment: Environment | undefined;
    readonly feed: FeedState;
    readonly can: (permission: Permission, place?: Place) => boolean;
    readonly holds: (permission: Permission) => boolean;
    readonly findScope: (scopeId: string) => ScopeNode | undefined;
    readonly findEnvironment: (environmentId: string | undefined) => Environment | undefined;
}

const WorkspaceContext = createContext<Workspace | null>(null);

export function useWorkspace(): Workspace {
    const workspace: Workspace | null = use(WorkspaceContext);

    if (workspace === null) {
        throw new Error("useWorkspace requires WorkspaceProvider");
    }

    return workspace;
}

interface ScopeProps {
    readonly environment: Environment | undefined;
    readonly children: ReactNode;
}

/** Views one environment whatever the address says, such as the one that an instance belongs to. */
export function EnvironmentScope({environment, children}: ScopeProps): ReactElement {
    const workspace: Workspace = useWorkspace();
    const value: Workspace = useMemo(() => ({...workspace, environment}), [workspace, environment]);

    return <WorkspaceContext value={value}>{children}</WorkspaceContext>;
}

/** Changes the viewed environment and keeps the rest of the address. */
export function useEnvironment(): (environment: Environment | undefined) => void {
    const navigate = useNavigate();

    return useCallback(environment => {
        void navigate({
            to: ".",
            search: previous => ({...previous, env: environment?.slug}),
        });
    }, [navigate]);
}

const POLL_PERIOD = 15_000;

function useFeed(workspaceId: string): FeedState {
    const client = useQueryClient();
    const [state, setFeedState] = useState<FeedState>("connecting");

    useEffect(() => followEvents({
        workspaceId,
        client,
        onState: setFeedState,
        onDenied: () => void client.invalidateQueries({queryKey: principalQuery.queryKey}),
    }), [workspaceId, client]);

    useEffect(() => {
        if (state !== "lost") {
            return;
        }

        const timer = setInterval(() => {
            void client.invalidateQueries({
                queryKey: [workspaceId],
                predicate: query => query.queryKey[1] !== "history",
            });
        }, POLL_PERIOD);

        return () => clearInterval(timer);
    }, [state, workspaceId, client]);

    return state;
}

interface ProviderProps {
    readonly access: Schema<"PrincipalAccess">;
    readonly principal: Schema<"Principal">;
    readonly children: ReactNode;
}

const NO_ENVIRONMENTS: readonly Environment[] = [];

export function WorkspaceProvider({access, principal, children}: ProviderProps): ReactElement | null {
    const {workspaceId, slug, name, grants, instanceGrants} = access;
    const scopes = useQuery(scopesQuery(workspaceId));
    const environments = useQuery(environmentsQuery(workspaceId));
    const selected: string | undefined = useSearch({strict: false, select: search => search.env});
    const feed: FeedState = useFeed(workspaceId);

    useEffect(() => {
        writePreference("workspace", slug);
        rememberWorkspace(slug);
    }, [slug]);

    const tree: ScopeTree = useMemo(() => buildTree(scopes.data ?? []), [scopes.data]);
    const instances: InstanceAccess = useMemo(() => indexAccess(instanceGrants), [instanceGrants]);

    const workspace: Workspace = useMemo(() => {
        const everything: readonly Environment[] = environments.data ?? NO_ENVIRONMENTS;
        const active: readonly Environment[] = everything.filter(item => item.archivedAt === undefined);
        const lookup = new Map(everything.map(item => [item.id, item]));

        return {
            id: workspaceId,
            slug,
            name,
            principal,
            tree,
            environments: active,
            archived: everything.filter(item => item.archivedAt !== undefined),
            environment: active.find(item => item.slug === selected),
            feed,
            can: (permission, place) => checkAccess(grants, tree, permission, place)
                || (instances.get(place?.instanceId ?? "")?.includes(permission) ?? false),
            holds: permission => holdsAnywhere(grants, instances, permission),
            findScope: scopeId => tree.nodes.get(scopeId),
            findEnvironment: environmentId => environmentId === undefined ? undefined : lookup.get(environmentId),
        };
    }, [environments.data, workspaceId, slug, name, principal, tree, selected, feed, grants, instances]);

    const failure: Error | null = scopes.error ?? environments.error;

    // A member without a grant can open the workspace but list nothing in it. The shell explains that state.
    if (failure !== null && !isCode(failure, "forbidden") && tree.root === undefined) {
        return (
            <main className="p-6">
                <Failure
                    error={failure}
                    subject={`the ${name} workspace`}
                    retry={() => Promise.all([scopes.refetch(), environments.refetch()])}
                />
            </main>
        );
    }

    if (scopes.isPending || environments.isPending) {
        return null;
    }

    return <WorkspaceContext value={workspace}>{children}</WorkspaceContext>;
}
