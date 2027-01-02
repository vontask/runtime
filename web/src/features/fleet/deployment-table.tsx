import type {InfiniteData} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {ReleaseName} from "@/features/releases/release-name";
import {DataTable, type Column} from "@/ui/data-table";
import {More} from "@/ui/ledger";
import {Divider, Item} from "@/ui/menu";
import {Moment, formatExact} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

import {CancelDialog} from "./cancel-dialog";
import {assessDeployment} from "./condition";
import {ScopeLink} from "./scope-link";

type Deployment = Schema<"Deployment">;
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
    /** Narrows the deployments that have loaded to those that contain this text. */
    readonly search?: string;
    /** Shows only the newest. Without it, older pages can be loaded. */
    readonly limit?: number;
}

export function describeProgress({total, succeeded, failed}: Schema<"DeploymentProgress">): string {
    const failures: string = failed > 0 ? `, ${failed} failed` : "";

    return total === 0 ? "No instances" : `${succeeded} of ${total}${failures}`;
}

export function DeploymentTable({query, hidden = [], empty, search = "", limit}: TableProps): ReactElement {
    const {slug, can, findScope, findEnvironment} = useWorkspace();
    const [cancelled, setCancelledDeployment] = useState<Deployment>();
    const navigate = useNavigate();
    const {data, error, refetch} = query;

    /** What a row shows, as far as somebody could search for it. */
    function listWords(deployment: Deployment): readonly string[] {
        const {applicationId, environmentId, author, message = ""} = deployment;

        return [
            assessDeployment(deployment).label,
            findScope(applicationId)?.scope.name ?? "",
            findEnvironment(environmentId)?.name ?? "",
            author.name,
            message,
        ];
    }

    if (error !== null) {
        return <Failure error={error} subject="deployments" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending />;
    }

    const text: string = search.trim().toLowerCase();

    const items: readonly Deployment[] = data.pages
        .flatMap(page => page.items)
        .filter(deployment => text === "" || listWords(deployment).join(" ").toLowerCase().includes(text))
        .slice(0, limit);

    if (items.length === 0) {
        const partial: boolean = text !== "" && query.hasNextPage;

        return (
            <>
                <p className="py-3 text-ink-mute">
                    {partial ? "No match among the newest deployments. Load more to search older ones." : empty}
                </p>
                {partial && <More query={query} />}
            </>
        );
    }

    const columns: readonly Column<Deployment>[] = [
        {
            key: "outcome",
            label: "Outcome",
            render: deployment => {
                const {tone, label} = assessDeployment(deployment);

                return (
                    <>
                        <Link
                            data-resource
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
                    </>
                );
            },
        },
        ...(hidden.includes("application") ? [] : [{
            key: "application",
            label: "Application",
            render: ({applicationId, environmentId}: Deployment) => (
                <ScopeLink scopeId={applicationId} environmentId={environmentId} />
            ),
        }]),
        ...(hidden.includes("environment") ? [] : [{
            key: "environment",
            label: "Environment",
            render: ({environmentId}: Deployment) => findEnvironment(environmentId)?.name,
        }]),
        {key: "release", label: "Release", render: ({releaseId}) => <ReleaseName releaseId={releaseId} />},
        {key: "instances", label: "Instances", render: ({progress}) => describeProgress(progress)},
        {
            key: "started",
            label: "Started",
            render: ({createdAt, author}) => (
                <><Moment at={createdAt} /> <span className="text-ink-mute">by {author.name}</span></>
            ),
        },
    ];

    function drawMenu(deployment: Deployment): ReactElement {
        const {id: deploymentId, kind, state, applicationId, environmentId, releaseId} = deployment;
        const permission = kind === "restart" ? "instance.control" : "deployment.create";
        const live: boolean = state === "awaiting_approval" || state === "pending" || state === "running";

        return (
            <>
                <Item
                    onSelect={() => void navigate({
                        to: "/$workspace/deployments/$deploymentId",
                        params: {workspace: slug, deploymentId},
                        search: previous => ({env: previous.env}),
                    })}
                >
                    Open
                </Item>
                {releaseId !== undefined && (
                    <Item
                        onSelect={() => void navigate({
                            to: "/$workspace/releases/$releaseId",
                            params: {workspace: slug, releaseId},
                            search: previous => ({env: previous.env}),
                        })}
                    >
                        Show what was deployed
                    </Item>
                )}
                {live && !deployment.cancelling && can(permission, {scopeId: applicationId, environmentId}) && (
                    <>
                        <Divider />
                        <Item icon="stop" danger onSelect={() => setCancelledDeployment(deployment)}>Cancel</Item>
                    </>
                )}
            </>
        );
    }

    function describeRow({applicationId, createdAt}: Deployment): string {
        return `${findScope(applicationId)?.scope.name ?? "the deployment"}, ${formatExact(createdAt)}`;
    }

    return (
        <>
            <DataTable
                label="Deployments"
                rows={items}
                columns={columns}
                identify={deployment => deployment.id}
                describe={describeRow}
                menu={drawMenu}
            />
            {limit === undefined && <More query={query} />}
            {cancelled !== undefined && (
                <CancelDialog deployment={cancelled} onClose={() => setCancelledDeployment(undefined)} />
            )}
        </>
    );
}
