import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {targetsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Status} from "@/ui/status";

import {describeLive, type LiveApplication, type LiveStep} from "./live-text";

interface StatusProps {
    readonly live: LiveApplication;
    readonly applicationId: string;
    readonly environmentId: string;
}

/** Whether the newest revision has reached the running instances, and what to do where it has not. */
export function LiveStatus({live, applicationId, environmentId}: StatusProps): ReactElement {
    const {label, tone, reason, advice, step} = describeLive(live);
    const {revision, path, deploymentId} = live;

    return (
        <div className="min-w-0">
            <span className="flex flex-wrap items-baseline gap-x-3">
                <Status tone={tone}>{label}</Status>
                <span className="font-mono text-note text-ink-mute">r{revision}</span>
            </span>
            {reason !== undefined && (
                <p className="mt-0.5 max-w-xl text-note text-ink-soft">
                    {reason}{" "}
                    {path !== undefined && <span className="block font-mono break-all">{path}</span>}
                    {advice}{" "}
                    {step !== undefined && (step.page !== "deployment" || deploymentId !== undefined) && (
                        <StepLink
                            page={step.page}
                            label={step.label}
                            applicationId={applicationId}
                            environmentId={environmentId}
                            deploymentId={deploymentId}
                        />
                    )}
                </p>
            )}
        </div>
    );
}

interface StepProps extends Omit<StatusProps, "live"> {
    readonly page: LiveStep;
    readonly label: string;
    readonly deploymentId: string | undefined;
}

function StepLink({page, label, applicationId, environmentId, deploymentId = ""}: StepProps): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const env: string | undefined = findEnvironment(environmentId)?.slug;
    const style = "font-medium text-ink underline decoration-edge underline-offset-3";

    if (page === "deployment") {
        return (
            <Link
                to="/$workspace/deployments/$deploymentId"
                params={{workspace: slug, deploymentId}}
                className={style}
            >
                {label}
            </Link>
        );
    }

    if (page === "applications") {
        return (
            <Link
                to="/$workspace/loop/$view"
                params={{workspace: slug, view: "applications"}}
                search={{env, scope: applicationId}}
                className={style}
            >
                {label}
            </Link>
        );
    }

    if (page === "agents") {
        return <Link to="/$workspace/agents" params={{workspace: slug}} className={style}>{label}</Link>;
    }

    return (
        <Link
            to="/$workspace/scopes/$scopeId/$view"
            params={{workspace: slug, scopeId: applicationId, view: page}}
            search={{env}}
            className={style}
        >
            {label}
        </Link>
    );
}

interface PlaceProps {
    readonly applicationId: string;
    readonly environmentId: string;
}

/** The same for an instance, whose own record does not say it. Nothing appears where no policy applies it live. */
export function InstanceLive({applicationId, environmentId}: PlaceProps): ReactElement | null {
    const {id} = useWorkspace();
    const {data} = useQuery(targetsQuery(id, {applicationId, environmentId}));
    const live: LiveApplication | undefined = data?.[0]?.live;

    return live === undefined || live.state === "current"
        ? null
        : <LiveStatus live={live} applicationId={applicationId} environmentId={environmentId} />;
}
