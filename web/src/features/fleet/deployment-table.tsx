import type {InfiniteData} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {ReleaseName} from "@/features/releases/release-name";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

import {assessDeployment} from "./condition";
import {ScopeLink} from "./scope-link";

type DeploymentColumn = "application" | "environment";

interface TableProps {
    readonly query: {
        readonly data: InfiniteData<Schema<"DeploymentPage">> | undefined;
        readonly error: Error | null;
        readonly hasNextPage: boolean;
        readonly isFetchingNextPage: boolean;
        readonly fetchNextPage: () => unknown;
        readonly refetch: () => unknown;
    };
    readonly hidden?: readonly DeploymentColumn[];
    readonly empty: string;
    /** Shows only the newest. Without it, older pages can be loaded. */
    readonly limit?: number;
}

export function describeProgress({total, succeeded, failed}: Schema<"DeploymentProgress">): string {
    const failures: string = failed > 0 ? `, ${failed} failed` : "";

    return total === 0 ? "No instances" : `${succeeded} of ${total}${failures}`;
}

export function DeploymentTable({query, hidden = [], empty, limit}: TableProps): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {data, error, refetch} = query;

    const columns = ([
        ["application", "Application"],
        ["environment", "Environment"],
    ] as const).filter(([key]) => !hidden.includes(key));

    if (error !== null) {
        return <Failure error={error} subject="deployments" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending />;
    }

    const items: readonly Schema<"Deployment">[] = data.pages.flatMap(page => page.items).slice(0, limit);

    if (items.length === 0) {
        return <p className="py-3 text-ink-mute">{empty}</p>;
    }

    return (
        <>
            <Ledger
                label="Deployments"
                columns={["Outcome", ...columns.map(([, label]) => label), "Release", "Instances", "Started"]}
            >
                {items.map(deployment => {
                    const {tone, label} = assessDeployment(deployment);

                    return (
                        <tr key={deployment.id}>
                            <Cell>
                                <Link
                                    to="/$workspace/deployments/$deploymentId"
                                    params={{workspace: slug, deploymentId: deployment.id}}
                                    search={previous => ({env: previous.env})}
                                    className="font-medium decoration-edge underline-offset-3 hover:underline"
                                >
                                    <Status tone={tone}>{label}</Status>
                                </Link>
                                {deployment.message !== undefined && deployment.message !== "" && (
                                    <span className="block max-w-md text-note text-ink-soft">{deployment.message}</span>
                                )}
                            </Cell>
                            {columns.map(([key, heading]) => (
                                <Cell key={key} label={heading}>
                                    {key === "application"
                                        ? (
                                            <ScopeLink
                                                scopeId={deployment.applicationId}
                                                environmentId={deployment.environmentId}
                                            />
                                        )
                                        : findEnvironment(deployment.environmentId)?.name}
                                </Cell>
                            ))}
                            <Cell label="Release"><ReleaseName releaseId={deployment.releaseId} /></Cell>
                            <Cell label="Instances">{describeProgress(deployment.progress)}</Cell>
                            <Cell label="Started">
                                <Moment at={deployment.createdAt} />{" "}
                                <span className="text-ink-mute">by {deployment.author.name}</span>
                            </Cell>
                        </tr>
                    );
                })}
            </Ledger>
            {limit === undefined && <More query={query} />}
        </>
    );
}
