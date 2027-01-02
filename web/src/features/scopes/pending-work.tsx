import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import {ApiError, type Schema} from "@/api/client";
import {effectiveQuery, releaseQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {useDraft} from "@/features/drafts/working-draft";
import {assessDeployment} from "@/features/fleet/condition";
import {countNoun} from "@/features/groups/group-text";
import {Button, buttonClass} from "@/ui/button";
import {Section} from "@/ui/page";
import {Glyph, type StatusTone} from "@/ui/status";

type Deployment = Schema<"Deployment">;

/** The newest revision that decided anything about an application, apart from what a draft would change. */
function findRevision({files, variables, workloadProvenance}: Schema<"Effective">): number {
    const layers: readonly Schema<"Provenance">[] = [
        ...files.flatMap(({provenance}) => provenance),
        ...variables.map(({provenance}) => provenance),
        ...workloadProvenance,
    ];

    return layers.reduce((newest, {revision = 0}) => Math.max(newest, revision), 0);
}

interface WorkItem {
    readonly key: string;
    readonly tone: StatusTone;
    readonly text: string;
    readonly detail: string;
    readonly action: ReactNode;
}

interface PendingProps {
    readonly node: ScopeNode;
    readonly environment: Environment;
    readonly target: Schema<"Target">;
    /** The newest deployments here, newest first. */
    readonly deployments: readonly Deployment[];
    readonly onDeploy: (environment: Environment) => void;
}

/** What has been decided but is not running yet. Absent when nothing is. */
export function PendingWork({node, environment, target, deployments, onDeploy}: PendingProps): ReactElement | null {
    const {id, slug, can, holds} = useWorkspace();
    const {id: scopeId, name} = node.scope;
    const {draft, changes} = useDraft();
    const readable: boolean = holds("config.read");
    const effective = useQuery({...effectiveQuery(id, {scopeId, environmentId: environment.id}), enabled: readable});
    const active: string | undefined = target.activeReleaseId;
    const release = useQuery({...releaseQuery(id, active ?? ""), enabled: active !== undefined});
    const lineage = new Set(traceLineage(node).map(({scope}) => scope.id));

    // Anything else, such as a lost connection, says nothing about the configuration.
    const unresolved: boolean = effective.error instanceof ApiError
        && (effective.error.status === 409 || effective.error.status === 422);

    const deployable: boolean = can("deployment.create", {scopeId, environmentId: environment.id});

    const drafted: number = changes.filter(change => lineage.has(change.scopeId)
        && (change.environmentId === undefined || change.environmentId === environment.id)).length;

    const underway: readonly Deployment[] = deployments
        .filter(({state}) => state === "awaiting_approval" || state === "pending" || state === "running");

    const outdated: boolean = effective.data !== undefined
        && release.data !== undefined
        && findRevision(effective.data) > release.data.revision;

    const deploy: ReactNode = deployable && underway.length === 0 && (
        <Button small onClick={() => onDeploy(environment)}>Deploy</Button>
    );

    const items: readonly WorkItem[] = [
        ...underway.map(deployment => {
            const {tone, label} = assessDeployment(deployment);
            const {progress: {succeeded, total}} = deployment;

            return {
                key: deployment.id,
                tone,
                text: label,
                detail: `${succeeded} of ${countNoun(total, "instance")} done`,
                action: (
                    <Link
                        to="/$workspace/deployments/$deploymentId"
                        params={{workspace: slug, deploymentId: deployment.id}}
                        search={previous => ({env: previous.env})}
                        className={buttonClass("plain", true)}
                    >
                        Open deployment
                    </Link>
                ),
            };
        }),
        ...(!unresolved ? [] : [{
            key: "invalid",
            tone: "warning" as const,
            text: "The configuration is incomplete",
            detail: effective.error?.message ?? "",
            action: (
                <Link
                    to="/$workspace/scopes/$scopeId/$view"
                    params={{workspace: slug, scopeId, view: "configuration"}}
                    search={previous => ({env: previous.env})}
                    className={buttonClass("plain", true)}
                >
                    Open configuration
                </Link>
            ),
        }]),
        ...(active !== undefined || underway.length > 0 ? [] : [{
            key: "first",
            tone: "waiting" as const,
            text: "Not deployed yet",
            detail: `${name} starts in ${environment.name} with its first deployment.`,
            action: deploy,
        }]),
        ...(outdated ? [{
            key: "published",
            tone: "waiting" as const,
            text: "Published changes are not deployed",
            detail: "The instances keep their present release until the next deployment.",
            action: deploy,
        }] : []),
        ...(draft === undefined || drafted === 0 ? [] : [{
            key: "draft",
            tone: "waiting" as const,
            text: countNoun(drafted, "unpublished change"),
            detail: `In the draft “${draft.title}”.`,
            action: (
                <Link
                    to="/$workspace/drafts/$draftId"
                    params={{workspace: slug, draftId: draft.id}}
                    search={previous => ({env: previous.env})}
                    className={buttonClass("plain", true)}
                >
                    Review
                </Link>
            ),
        }]),
    ];

    if (items.length === 0) {
        return null;
    }

    return (
        <Section title="Pending">
            <ul className="border-t border-rule">
                {items.map(({key, tone, text, detail, action}) => (
                    <li key={key} className="flex min-h-11 items-center gap-x-4 border-b border-rule py-1.5">
                        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-4">
                            <span className="inline-flex items-center gap-1.5 font-medium">
                                <Glyph tone={tone} />
                                {text}
                            </span>
                            <span className="min-w-0 text-ink-soft">{detail}</span>
                        </div>
                        {action}
                    </li>
                ))}
            </ul>
        </Section>
    );
}
