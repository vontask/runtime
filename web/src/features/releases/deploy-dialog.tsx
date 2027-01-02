import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {api, createKey, isCode, unwrap, type Schema} from "@/api/client";
import {
    effectivePolicyQuery,
    effectiveQuery,
    manifestQuery,
    releaseQuery,
    releasesQuery,
    targetsQuery,
    workspaceQuery,
} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {isFields} from "@/features/configuration/workload-layers";
import {listLeftOut, useDraft} from "@/features/drafts/working-draft";
import {countNoun} from "@/features/groups/group-text";
import {MODES} from "@/features/hooks/hook-text";
import {TargetDialog} from "@/features/scopes/target-dialog";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Select} from "@/ui/field";
import {formatExact} from "@/ui/moment";
import {Callout, Pending, Refusal} from "@/ui/notice";

import {compareContents, readEffective, readManifest, type Comparison} from "./compare";

const LATEST = "latest";

interface DialogProps {
    readonly node: ScopeNode;
    readonly environment: Environment;
    /** Preselects an earlier release, which is how a rollback starts. */
    readonly releaseId?: string;
    readonly onClose: () => void;
}

export function DeployDialog({node, environment, releaseId, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const targets = useQuery(targetsQuery(id, {applicationId: node.scope.id, environmentId: environment.id}));
    const [target] = targets.data ?? [];

    if (targets.data !== undefined && target === undefined) {
        return <TargetDialog node={node} environment={environment} target={undefined} onClose={onClose} />;
    }

    return (
        <Dialog open title={`Deploy ${node.scope.name} to ${environment.name}`} onClose={onClose}>
            {target === undefined
                ? <div className="px-5 pb-5"><Pending rows={3} /><Refusal error={targets.error} /></div>
                : (
                    <DeployForm
                        node={node}
                        environment={environment}
                        target={target}
                        initial={releaseId ?? LATEST}
                        onClose={onClose}
                    />
                )}
        </Dialog>
    );
}

interface FormProps {
    readonly node: ScopeNode;
    readonly environment: Environment;
    readonly target: Schema<"Target">;
    readonly initial: string;
    readonly onClose: () => void;
}

function DeployForm({node, environment, target, initial, onClose}: FormProps): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {scope} = node;
    const place = {scopeId: scope.id, environmentId: environment.id};
    const creatable: boolean = can("release.create", place);
    const [choice, setReleaseChoice] = useState(initial === LATEST && !creatable ? "" : initial);
    const [running, setLiveChoice] = useState(false);
    const [mode, setHookMode] = useState<Schema<"ChangeHookMode"> | "">("");
    // One key for each dialog lets a retry after a lost response find the first deployment.
    const [key] = useState(createKey);
    const workspace = useQuery(workspaceQuery(id));
    const releases = useInfiniteQuery(releasesQuery(id, {applicationId: scope.id, environmentId: environment.id}));
    const effective = useQuery({...effectiveQuery(id, place), enabled: choice === LATEST});

    // Failing to read it changes nothing here, because the server decides when the deployment is created.
    const policy = useQuery({
        ...effectivePolicyQuery(id, {kind: "deployment", ...place}),
        enabled: can("config.read", place),
    });

    const active = useQuery({
        ...releaseQuery(id, target.activeReleaseId ?? ""),
        enabled: target.activeReleaseId !== undefined,
    });

    const chosen = useQuery({...releaseQuery(id, choice), enabled: choice !== LATEST && choice !== ""});

    const before = useQuery({
        ...manifestQuery(id, target.activeReleaseId ?? ""),
        enabled: target.activeReleaseId !== undefined,
    });

    const after = useQuery({...manifestQuery(id, choice), enabled: choice !== LATEST && choice !== ""});
    const client = useQueryClient();
    const navigate = useNavigate();
    const {draft, changes} = useDraft();
    const drafted: number = listLeftOut(changes, node, environment.id).length;
    const revision: number | undefined = workspace.data?.revision;
    const listed: readonly Schema<"Release">[] = releases.data?.pages.flatMap(page => page.items) ?? [];

    const missing: boolean = choice !== LATEST
        && choice !== ""
        && chosen.data !== undefined
        && !listed.some(release => release.id === choice);

    const options: readonly Schema<"Release">[] = missing && chosen.data !== undefined
        ? [chosen.data, ...listed]
        : listed;

    function compare(): Comparison | undefined {
        if (active.data === undefined || before.data === undefined) {
            return undefined;
        }

        const current = readManifest(active.data.digest, before.data);

        if (choice === LATEST) {
            return effective.data === undefined ? undefined : compareContents(current, readEffective(effective.data));
        }

        return after.data === undefined || chosen.data === undefined
            ? undefined
            : compareContents(current, readManifest(chosen.data.digest, after.data));
    }

    const ruled: boolean = declaresRules(choice === LATEST ? effective.data?.workload : after.data?.workload);
    const replaceable: boolean = target.activeReleaseId !== undefined && target.replicas > 0;
    const live: boolean = replaceable && running;
    const hookMode: Schema<"ChangeHookMode"> | undefined = ruled && mode !== "" ? mode : undefined;

    const mutation = useMutation({
        mutationFn: async () => {
            const options = {
                ...(live ? {live} : {}),
                ...(hookMode === undefined ? {} : {changeHooks: hookMode}),
            };

            const variant = `${live}-${hookMode ?? "configured"}`;

            if (choice === LATEST) {
                const created = await unwrap(api.POST("/workspaces/{workspaceId}/release-deployments", {
                    params: {path: {workspaceId: id}, header: {"Idempotency-Key": `${key}-${variant}`}},
                    body: {
                        applicationId: scope.id,
                        environmentId: environment.id,
                        ...(revision === undefined ? {} : {revision}),
                        ...options,
                    },
                }));

                return created.deployment;
            }

            return unwrap(api.POST("/workspaces/{workspaceId}/deployments", {
                params: {path: {workspaceId: id}, header: {"Idempotency-Key": `${key}-${choice}-${variant}`}},
                body: {releaseId: choice, ...options},
            }));
        },
        onSuccess: async deployment => {
            await client.invalidateQueries({
                queryKey: [id],
                predicate: query => query.queryKey[1] !== "history",
            });

            onClose();

            await navigate({
                to: "/$workspace/deployments/$deploymentId",
                params: {workspace: slug, deploymentId: deployment.id},
                search: previous => ({env: previous.env}),
            });
        },
    });

    const governed: boolean = policy.data?.sources
        .some(source => source.applies && source.policy.settings.approvals > 0) ?? false;

    const unresolved: Error | null = choice === LATEST ? effective.error : null;
    const unpublished: boolean = choice === LATEST && revision === 0;

    return (
        <Form
            action={target.replicas === 0 ? "Set release" : "Deploy"}
            tone={drafted > 0 ? "plain" : "primary"}
            busy={mutation.isPending}
            blocked={choice === "" || unresolved !== null || unpublished || workspace.isPending}
            error={mutation.error}
            onSubmit={() => mutation.mutate()}
            onCancel={onClose}
        >
            <Field label="Release">
                {links => (
                    <Select {...links} value={choice} onChange={event => setReleaseChoice(event.target.value)}>
                        <option value="" disabled>Choose a release</option>
                        {creatable && (
                            <option value={LATEST}>
                                Latest configuration{revision === undefined ? "" : `, revision ${revision}`}
                            </option>
                        )}
                        {options.map(release => (
                            <option key={release.id} value={release.id}>
                                Revision {release.revision} {release.digest.slice(0, 7)},{" "}
                                {formatExact(release.createdAt)}
                                {release.id === target.activeReleaseId ? " (active)" : ""}
                            </option>
                        ))}
                    </Select>
                )}
            </Field>
            {draft !== undefined && drafted > 0 && (
                <Callout tone="warning">
                    <p className="font-semibold">
                        {countNoun(drafted, "draft change")} {drafted === 1 ? "is" : "are"} not included
                    </p>
                    <p>
                        A deployment uses only published configuration.{" "}
                        <Link
                            to="/$workspace/drafts/$draftId"
                            params={{workspace: slug, draftId: draft.id}}
                            search={previous => ({env: previous.env})}
                            onClick={onClose}
                            className="underline underline-offset-3"
                        >
                            Review and publish the draft
                        </Link>{" "}
                        first if these changes should take effect.
                    </p>
                </Callout>
            )}
            {unpublished && (
                <Callout tone="warning">
                    Nothing has been published in this workspace. Publish a configuration first.
                </Callout>
            )}
            {unresolved !== null && !unpublished && !isCode(unresolved, "not_found") && (
                <Callout tone="warning">
                    <p className="font-semibold">The latest configuration does not resolve</p>
                    <p>{unresolved.message}</p>
                </Callout>
            )}
            {!unpublished && <ChangeSummary comparison={compare()} first={target.activeReleaseId === undefined} />}
            {replaceable && (
                <Checkbox
                    label="Apply while the application runs"
                    note="Files are replaced without a restart. It is refused when the change needs one."
                    checked={running}
                    onChange={setLiveChoice}
                />
            )}
            {ruled && (
                <Field label="Change hooks" hint="What happens to hooks whose files this deployment changes.">
                    {links => (
                        <Select
                            {...links}
                            value={mode}
                            onChange={event => setHookMode(event.target.value as Schema<"ChangeHookMode"> | "")}
                        >
                            <option value="">As each hook is configured</option>
                            {Object.entries(MODES).map(([value, label]) => (
                                <option key={value} value={value}>{label}</option>
                            ))}
                        </Select>
                    )}
                </Field>
            )}
            {!live && <p className="text-ink-soft">{describeRollout(target)}</p>}
            {governed && (
                <p className="font-medium">
                    This needs approval first. It waits, and changes nothing, until it is approved and started.
                </p>
            )}
        </Form>
    );
}

/** Whether a workload has rules for change hooks, which the choice of a mode would apply to. */
function declaresRules(workload: unknown): boolean {
    const hooks: unknown = isFields(workload) ? workload["hooks"] : undefined;
    const changes: unknown = isFields(hooks) ? hooks["changes"] : undefined;
    const rules: unknown = isFields(changes) ? changes["rules"] : undefined;

    return isFields(rules) && Object.keys(rules).length > 0;
}

function describeRollout({replicas, maxUnavailable}: Schema<"Target">): string {
    if (replicas === 0) {
        return "This is scaled to zero, so nothing starts. Instances use this release once you raise the count.";
    }

    if (replicas === 1) {
        return "The instance stops while its files change. If it does not become ready, the previous release returns.";
    }

    return `${replicas} instances update, at most ${maxUnavailable} at a time, and each one stops `
        + "while its files change. An instance that does not become ready returns to its previous release.";
}

interface PathProps {
    readonly verb: string;
    readonly paths: readonly string[];
}

const SHOWN = 6;

function PathList({verb, paths}: PathProps): ReactElement {
    return (
        <>
            {paths.slice(0, SHOWN).map(path => (
                <li key={path} className="flex gap-2">
                    <span className="w-16 shrink-0 text-ink-mute">{verb}</span>
                    <span className="min-w-0 break-all">{path}</span>
                </li>
            ))}
            {paths.length > SHOWN && (
                <li className="pl-18 text-note text-ink-mute">
                    {paths.length - SHOWN} more
                </li>
            )}
        </>
    );
}

interface SummaryProps {
    readonly comparison: Comparison | undefined;
    readonly first: boolean;
}

export function ChangeSummary({comparison, first}: SummaryProps): ReactElement | null {
    if (first) {
        return <p className="text-ink-soft">This is the first release here, so there is nothing to compare or return to.</p>;
    }

    if (comparison === undefined) {
        return null;
    }

    const {identical, added, changed, removed, variables, workload} = comparison;

    if (identical) {
        return <Callout>Identical to the active release. Deploying it changes nothing.</Callout>;
    }

    return (
        <section aria-label="Changes from the active release">
            <h3 className="font-medium">Compared with the active release</h3>
            <ul className="mt-1.5 max-h-52 overflow-y-auto rounded-sm bg-sunk px-3 py-2">
                <PathList verb="Added" paths={added} />
                <PathList verb="Changed" paths={changed} />
                <PathList verb="Removed" paths={removed} />
                <PathList verb="Variable" paths={variables.map(name => `\${${name}}`)} />
                {workload && <li>Container and resources change</li>}
                {added.length + changed.length + removed.length + variables.length === 0 && !workload && (
                    <li>Only secret versions differ</li>
                )}
            </ul>
        </section>
    );
}
