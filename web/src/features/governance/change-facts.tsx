import {useQuery} from "@tanstack/react-query";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {instanceQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {RetentionPreview} from "@/features/assets/retention-preview";
import {countDays, describeLimits} from "@/features/assets/retention-text";
import {countNoun, describeRule} from "@/features/groups/group-text";
import {quotaPrincipal, quotaResourceLabel, quotaValue} from "@/features/quotas/quota-text";
import {INCLUDED_TEXT} from "@/features/settings/grant-effects";
import {labelPermission, labelRole, ROLES} from "@/features/settings/roles";

import type {Directory} from "./change-text";
import {PolicyPlace} from "./policy-place";
import {describeSettings, type PersonNames} from "./policy-text";

interface FactProps {
    readonly label: string;
    readonly children: ReactNode;
}

function Fact({label, children}: FactProps): ReactElement {
    return (
        <div className="grid gap-x-6 border-b border-rule py-2.5 sm:grid-cols-[10rem_minmax(0,1fr)]">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="min-w-0 break-words first-letter:uppercase">{children}</dd>
        </div>
    );
}

function NameList({names}: {readonly names: readonly string[]}): ReactElement {
    return <ul>{names.map(name => <li key={name}>{name}</li>)}</ul>;
}

function InstanceName({instanceId}: {readonly instanceId: string}): ReactElement {
    const {id} = useWorkspace();
    const {data} = useQuery(instanceQuery(id, instanceId));

    return <code className="font-mono text-code">{data?.name ?? instanceId}</code>;
}

interface QuotaProps {
    readonly subject: Schema<"QuotaSubject">;
    readonly action: Schema<"ProposalAction">;
    readonly open: boolean;
    readonly directory: Directory;
}

function QuotaFacts({subject, action, open, directory}: QuotaProps): ReactElement {
    const {resource, unit, scopeId, scopePath, principalKind, principalId, principalName} = subject;
    const {currentLimit, proposedLimit, used} = subject;

    // A reader who may not learn the principal still learns that the quota is not for everyone.
    const principal: string = principalKind !== undefined && principalId === undefined
        ? `One ${principalKind} you cannot see`
        : quotaPrincipal(principalKind, principalId, principalName);

    return (
        <dl className="border-t border-edge">
            <Fact label="Resource">{quotaResourceLabel(resource)}</Fact>
            <Fact label="Where">{directory.nameScope(scopeId) ?? scopePath ?? "A place you cannot see"}</Fact>
            <Fact label="Who">{principal}</Fact>
            {currentLimit !== undefined && (
                <Fact label={open ? "Limit now" : "Limit before"}>{quotaValue(unit, currentLimit)}</Fact>
            )}
            <Fact label={open ? "Would be" : "Asked for"}>
                {action === "quota.delete" || proposedLimit === undefined
                    ? "No limit from this quota"
                    : quotaValue(unit, proposedLimit)}
            </Fact>
            {used !== undefined && <Fact label="In use">{quotaValue(unit, used)}</Fact>}
        </dl>
    );
}

interface FactsProps {
    readonly change: Schema<"ProposalChange">;
    readonly directory: Directory & {readonly names: PersonNames};
    /** Whether the change is still to come. Afterwards the present state is no longer what it would replace. */
    readonly open: boolean;
}

/** What an administrative change would do, beside what holds now where that is known. */
export function ChangeFacts({change, directory, open}: FactsProps): ReactElement | null {
    const {findEnvironment, findScope} = useWorkspace();
    const {action, resourceId, policy, update, grant, parentId, retention, contentRetention, role, mapping} = change;
    const {grantUpdate, group, instanceGrant} = change;
    const {names, nameScope, nameContainer, nameSubject, findPolicy, findGrant, findRole} = directory;
    const held: Schema<"Policy"> | undefined = policy === undefined ? findPolicy(resourceId) : undefined;
    const access: Schema<"GrantCreate"> | Schema<"Grant"> | undefined = grant ?? findGrant(resourceId);

    if (action.startsWith("quota.") && change.quotaSubject !== undefined) {
        return <QuotaFacts subject={change.quotaSubject} action={action} open={open} directory={directory} />;
    }

    if (action === "policy.create" && policy !== undefined) {
        return (
            <dl className="border-t border-edge">
                <Fact label="Covers"><PolicyPlace policy={policy} /></Fact>
                <Fact label="Asks for">{describeSettings(policy.settings, policy.kind, names)}</Fact>
                <Fact label="Mandatory">{policy.settings.mandatory ? "Yes, for everything below" : "No"}</Fact>
            </dl>
        );
    }

    if (action.startsWith("policy.") && held !== undefined) {
        return (
            <dl className="border-t border-edge">
                <Fact label="Covers"><PolicyPlace policy={held} /></Fact>
                {open && (
                    <Fact label="Asks for now">
                        {describeSettings(held.settings, held.kind, names)}
                        {held.settings.mandatory && " Mandatory for everything below."}
                    </Fact>
                )}
                {update !== undefined && (
                    <Fact label={open ? "Would ask for" : "Asked for"}>
                        {describeSettings(update.settings, held.kind, names)}
                        {update.settings.mandatory && " Mandatory for everything below."}
                    </Fact>
                )}
            </dl>
        );
    }

    if (action.startsWith("grant.") && access !== undefined) {
        const environment: string | undefined = findEnvironment(access.environmentId)?.name;
        const subject: string | undefined = "subject" in access ? access.subject.name : nameSubject(access.subjectId);

        const custom: Schema<"RoleDefinition"> | undefined = findRole(access.roleId);

        return (
            <dl className="border-t border-edge">
                <Fact label="Who">{subject ?? <code className="font-mono text-code">{resourceId}</code>}</Fact>
                <Fact label="Role">
                    {labelRole(access.role, custom?.name)}
                    <span className="block text-note text-ink-mute">
                        {access.role === "custom"
                            ? custom?.permissions.map(labelPermission).join(", ")
                            : ROLES[access.role].detail}
                    </span>
                </Fact>
                <Fact label="Where">
                    {nameScope(access.scopeId) ?? "A place you cannot see"}
                    {access.environmentId !== undefined && `, ${environment ?? "one environment"} only`}
                </Fact>
                {grantUpdate !== undefined && (
                    <>
                        {open && access.included !== undefined && (
                            <Fact label="Included now">{INCLUDED_TEXT[access.included].detail}</Fact>
                        )}
                        <Fact label={open ? "Would become" : "Became"}>
                            {INCLUDED_TEXT[grantUpdate.included].detail}
                        </Fact>
                    </>
                )}
                {grant?.included !== undefined && findScope(grant.scopeId)?.scope.kind === "group" && (
                    <Fact label="Included instances">{INCLUDED_TEXT[grant.included].detail}</Fact>
                )}
            </dl>
        );
    }

    if (action === "group.update" && group !== undefined) {
        const {includeScopes = [], removeScopeIds = [], includeInstanceIds = [], removeInstanceIds = []} = group;

        return (
            <dl className="border-t border-edge">
                {includeScopes.length > 0 && (
                    <Fact label="Includes">
                        <NameList
                            names={includeScopes.map(({scopeId, environmentIds = []}) => {
                                const places: readonly string[] = environmentIds
                                    .map(place => findEnvironment(place)?.name ?? "one environment");

                                const name: string = nameScope(scopeId) ?? "something you cannot see";

                                return places.length === 0 ? name : `${name}, ${places.join(", ")} only`;
                            })}
                        />
                    </Fact>
                )}
                {includeInstanceIds.length > 0 && (
                    <Fact label="Includes">{countNoun(includeInstanceIds.length, "instance")}</Fact>
                )}
                {removeScopeIds.length > 0 && (
                    <Fact label="Removes">
                        <NameList names={removeScopeIds.map(id => nameScope(id) ?? "something you cannot see")} />
                    </Fact>
                )}
                {removeInstanceIds.length > 0 && (
                    <Fact label="Removes">{countNoun(removeInstanceIds.length, "instance")}</Fact>
                )}
                {group.rule !== undefined && (
                    <Fact label="Rule">
                        Every instance {describeRule(group.rule, {
                            nameApplication: nameScope,
                            nameEnvironment: id => findEnvironment(id)?.name,
                        })}
                    </Fact>
                )}
                {group.clearRule === true && <Fact label="Rule">Removed</Fact>}
                <Fact label="Settings">Stay as they are</Fact>
            </dl>
        );
    }

    if (action === "instance_grant.create" && instanceGrant !== undefined) {
        return (
            <dl className="border-t border-edge">
                <Fact label="Who">{nameSubject(instanceGrant.subjectId) ?? "Somebody you cannot see"}</Fact>
                <Fact label="Role">{labelRole(instanceGrant.role, findRole(instanceGrant.roleId)?.name)}</Fact>
                <Fact label="Instance"><InstanceName instanceId={instanceGrant.instanceId} /></Fact>
            </dl>
        );
    }

    if (action === "role.update" && role !== undefined) {
        const present: Schema<"RoleDefinition"> | undefined = findRole(resourceId);

        return (
            <dl className="border-t border-edge">
                {role.name !== undefined && <Fact label="Name">{role.name}</Fact>}
                {open && present !== undefined && (
                    <Fact label="Allows now">{present.permissions.map(labelPermission).join(", ")}</Fact>
                )}
                {role.permissions !== undefined && (
                    <Fact label={open ? "Would allow" : "Allowed"}>
                        {role.permissions.map(labelPermission).join(", ")}
                    </Fact>
                )}
            </dl>
        );
    }

    if (action === "group_mapping.create" && mapping !== undefined) {
        const environment: string | undefined = findEnvironment(mapping.environmentId)?.name;

        return (
            <dl className="border-t border-edge">
                <Fact label="Group"><code className="font-mono text-code">{mapping.group}</code></Fact>
                <Fact label="Role">{labelRole(mapping.role, findRole(mapping.roleId)?.name)}</Fact>
                <Fact label="Where">
                    {nameScope(mapping.scopeId) ?? "A place you cannot see"}
                    {mapping.environmentId !== undefined && `, ${environment ?? "one environment"} only`}
                </Fact>
            </dl>
        );
    }

    if (action === "scope.move") {
        const parent = resourceId === undefined ? undefined : findScope(resourceId)?.parent?.scope.id;

        return (
            <dl className="border-t border-edge">
                {open && <Fact label="Inside now">{nameContainer(parent) ?? "A place you cannot see"}</Fact>}
                <Fact label={open ? "Would be inside" : "Moved into"}>
                    {nameContainer(parentId) ?? "A place you cannot see"}
                </Fact>
            </dl>
        );
    }

    if (action === "scope.archive") {
        return (
            <dl className="border-t border-edge">
                <Fact label="Instances">
                    {change.archival?.retireInstances === true
                        ? "Every instance is retired. Its data is retained as usual."
                        : "Refused while an instance exists."}
                </Fact>
                <Fact label="Settings and history">Kept, and can be restored</Fact>
            </dl>
        );
    }

    if (action === "scope.restore") {
        return (
            <dl className="border-t border-edge">
                <Fact label="Configuration">
                    {change.restoration?.allowViolations === true
                        ? "Restored even when it does not fit what is in use now."
                        : "Must fit what is in use now."}
                </Fact>
            </dl>
        );
    }

    if (action === "scope.delete") {
        return (
            <p className="text-ink-soft">
                It can never be restored. Its revisions, releases, and audit records stay readable.
            </p>
        );
    }

    if (action === "retention.update" && retention?.days !== undefined) {
        return <p className="text-ink-soft">Older records are removed for good. An export keeps them elsewhere.</p>;
    }

    if (action === "content_retention.update" && contentRetention !== undefined) {
        return (
            <dl className="border-t border-edge">
                <Fact label="Releases">
                    {describeLimits(contentRetention.releaseCount, contentRetention.releaseDays)}
                </Fact>
                <Fact label="Revisions">
                    {describeLimits(contentRetention.revisionCount, contentRetention.revisionDays)}
                </Fact>
                <Fact label="Grace period">{countDays(contentRetention.graceDays)}</Fact>
                {open && <Fact label="Would remove"><RetentionPreview rule={contentRetention} /></Fact>}
            </dl>
        );
    }

    return null;
}
