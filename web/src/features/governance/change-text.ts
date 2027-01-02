import type {Permission, Place} from "@/api/access";
import type {Schema} from "@/api/client";
import {quotaResourceLabel, quotaValue} from "@/features/quotas/quota-text";
import {nameRole} from "@/features/settings/roles";

import {POLICY_KINDS} from "./policy-text";

type Change = Schema<"ProposalChange">;

const HIDDEN_SCOPE = "a place you cannot see";

/** Looks up names the reader can see. Each returns undefined for something hidden or already removed. */
export interface Directory {
    readonly nameScope: (scopeId: string | undefined) => string | undefined;
    /** Names a scope as somewhere to move into, where the root is the workspace rather than everything in it. */
    readonly nameContainer: (scopeId: string | undefined) => string | undefined;
    readonly nameSubject: (subjectId: string | undefined) => string | undefined;
    /** The scope, or the nearest one above it that is in use, because nobody holds access to an archived one alone. */
    readonly findUsed: (scopeId: string | undefined) => string | undefined;
    readonly findPolicy: (policyId: string | undefined) => Schema<"Policy"> | undefined;
    readonly findGrant: (grantId: string | undefined) => Schema<"Grant"> | undefined;
    readonly findRole: (roleId: string | undefined) => Schema<"RoleDefinition"> | undefined;
}

function describeRetention(days: number | undefined): string {
    return days === undefined ? "Keep audit records for good" : `Keep audit records for ${days} days`;
}

/** Names a quota change, where a proposal's subject says what a change of an existing quota concerns. */
function describeQuota(change: Change, directory: Directory): string {
    const {action, quota, quotaSubject} = change;
    const scopeId: string | undefined = quota?.scopeId ?? quotaSubject?.scopeId;
    const resource: Schema<"QuotaResource"> | undefined = quota?.resource ?? quotaSubject?.resource;
    const place: string = directory.nameScope(scopeId) ?? quotaSubject?.scopePath ?? HIDDEN_SCOPE;
    const named: string = resource === undefined ? "a" : `the ${quotaResourceLabel(resource).toLowerCase()}`;

    if (action === "quota.create") {
        const limit: string = quota === undefined || quotaSubject === undefined
            ? ""
            : ` of ${quotaValue(quotaSubject.unit, quota.limit)}`;

        return `Add ${resource === undefined ? "a" : `the ${quotaResourceLabel(resource).toLowerCase()}`} `
            + `quota${limit} on ${place}`;
    }

    return `${action === "quota.update" ? "Change" : "Delete"} ${named} quota on ${place}`;
}

/** Names an administrative change as an instruction, so it reads the same in a list, a heading, and a dialog. */
export function describeChange(change: Change, directory: Directory): string {
    const {action, resourceId, policy, grant, parentId, retention, restart, enabled, mapping, instanceGrant} = change;
    const {nameScope, nameContainer, nameSubject, findPolicy, findGrant, findRole} = directory;

    switch (action) {
        case "policy.create": {
            const kind: string = policy === undefined ? "a" : `a ${POLICY_KINDS[policy.kind].label.toLowerCase()}`;

            return `Add ${kind} policy on ${nameScope(policy?.scopeId) ?? HIDDEN_SCOPE}`;
        }
        case "policy.update":
        case "policy.delete": {
            const verb: string = action === "policy.update" ? "Change" : "Delete";
            const held: Schema<"Policy"> | undefined = findPolicy(resourceId);

            return held === undefined
                ? `${verb} a policy`
                : `${verb} the ${POLICY_KINDS[held.kind].label.toLowerCase()} policy on `
                    + (nameScope(held.scopeId) ?? HIDDEN_SCOPE);
        }
        case "grant.create":
            if (grant === undefined) {
                return "Grant access";
            }

            return `Give ${nameSubject(grant.subjectId) ?? `a ${grant.subjectKind === "token" ? "token" : "person"}`} `
                + `the ${nameRole(grant.role, findRole(grant.roleId)?.name)} role on `
                + (nameScope(grant.scopeId) ?? HIDDEN_SCOPE);
        case "grant.delete": {
            const held: Schema<"Grant"> | undefined = findGrant(resourceId);

            return held === undefined
                ? "Remove someone's access"
                : `Remove ${held.subject.name}'s ${nameRole(held.role, held.roleName)} access on `
                    + (nameScope(held.scopeId) ?? HIDDEN_SCOPE);
        }
        case "member.delete":
            return `Remove ${nameSubject(resourceId) ?? "a member"} from the workspace`;
        case "role.update": {
            const named: string | undefined = findRole(resourceId)?.name;

            return named === undefined ? "Change a custom role" : `Change the ${named} role`;
        }
        case "group_mapping.create": {
            if (mapping === undefined) {
                return "Give an identity provider's group a role";
            }

            const role: string = nameRole(mapping.role, findRole(mapping.roleId)?.name);

            return `Give the group ${mapping.group} the ${role} role on ${nameScope(mapping.scopeId) ?? HIDDEN_SCOPE}`;
        }
        case "group_mapping.delete":
            return "Remove the access of an identity provider's group";
        case "scope.move":
            return `Move ${nameScope(resourceId) ?? "an application or group"} `
                + `into ${nameContainer(parentId) ?? HIDDEN_SCOPE}`;
        case "scope.archive":
            return `Archive ${nameScope(resourceId) ?? HIDDEN_SCOPE}`;
        case "scope.restore":
            return `Restore ${nameScope(resourceId) ?? HIDDEN_SCOPE}`;
        case "scope.delete":
            return `Delete ${change.confirmation ?? nameScope(resourceId) ?? HIDDEN_SCOPE} for good`;
        case "retention.update":
            return describeRetention(retention?.days);
        case "content_retention.update":
            return "Change which releases and revisions keep their assets";
        case "audit.restart":
            return restart === undefined
                ? "Continue the broken audit log"
                : `Continue the audit log after its break at record ${restart.sequence.toLocaleString("en-AU")}`;
        case "destination.update":
            return `${enabled === false ? "Stop" : "Start"} delivering audit records to a destination`;
        case "destination.delete":
            return "Delete an audit destination";
        case "webhook.update":
            return "Change a webhook";
        case "webhook.delete":
            return "Delete a webhook";
        case "grant.update": {
            const held: Schema<"Grant"> | undefined = findGrant(resourceId);

            return held === undefined
                ? "Change how someone's access treats included instances"
                : `Change how ${held.subject.name}'s ${nameRole(held.role, held.roleName)} access on `
                    + `${nameScope(held.scopeId) ?? HIDDEN_SCOPE} treats included instances`;
        }
        case "group.update":
            return `Change what ${nameScope(resourceId) ?? "a group you cannot see"} includes`;
        case "instance_grant.create":
            return `Give ${nameSubject(instanceGrant?.subjectId) ?? "somebody"} access to one instance`;
        case "instance_grant.delete":
            return "Remove access to one instance";
        case "instance_access.approve":
            return "Approve access to included instances";
        case "quota.create":
        case "quota.update":
        case "quota.delete":
            return describeQuota(change, directory);
        case "mirror.update":
            if (change.mirror?.enabled === undefined) {
                return "Change the Git mirror";
            }

            return change.mirror.enabled ? "Enable the Git mirror" : "Disable the Git mirror";
        case "mirror.delete":
            return "Delete the Git mirror";
    }
}

export interface Demand {
    readonly permission: Permission;
    /** Undefined when the change names something that no longer exists or is hidden. */
    readonly place: Place | undefined;
}

function pickPlace(held: Place | undefined): Place | undefined {
    return held === undefined ? undefined : {scopeId: held.scopeId, environmentId: held.environmentId};
}

/** What somebody needs to carry the change out. Approval never replaces it. */
export function readDemand(change: Change, {findPolicy, findGrant, findUsed}: Directory): Demand {
    const {action, resourceId, policy, grant, mapping} = change;

    switch (action) {
        case "policy.create":
            return {permission: "policy.manage", place: pickPlace(policy)};
        case "policy.update":
        case "policy.delete":
            return {permission: "policy.manage", place: pickPlace(findPolicy(resourceId))};
        case "grant.create":
            return {permission: "access.manage", place: pickPlace(grant)};
        case "grant.update":
        case "grant.delete":
            return {permission: "access.manage", place: pickPlace(findGrant(resourceId))};
        case "group.update":
            return {permission: "group.manage", place: {scopeId: resourceId}};
        case "group_mapping.create":
            return {permission: "access.manage", place: pickPlace(mapping)};
        case "group_mapping.delete":
        case "role.update":
        case "member.delete":
            return {permission: "access.manage", place: {}};
        case "instance_grant.create":
        case "instance_grant.delete":
        case "instance_access.approve":
            // The change names instances and requests, whose places nothing here can look up.
            return {permission: "access.manage", place: undefined};
        case "scope.move":
        case "scope.archive":
            return {permission: "scope.manage", place: {scopeId: resourceId}};
        case "scope.restore":
        case "scope.delete": {
            const used: string | undefined = findUsed(resourceId);

            return {permission: "scope.manage", place: used === undefined ? undefined : {scopeId: used}};
        }
        case "quota.create":
        case "quota.update":
        case "quota.delete": {
            const scopeId: string | undefined = change.quota?.scopeId ?? change.quotaSubject?.scopeId;

            return {permission: "policy.manage", place: scopeId === undefined ? undefined : {scopeId}};
        }
        case "retention.update":
        case "content_retention.update":
        case "audit.restart":
        case "destination.update":
        case "destination.delete":
        case "webhook.update":
        case "webhook.delete":
            return {permission: "policy.manage", place: {}};
        case "mirror.update":
        case "mirror.delete":
            return {permission: "workspace.manage", place: {}};
    }
}
