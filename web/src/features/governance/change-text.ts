import type {Permission, Place} from "@/api/access";
import type {Schema} from "@/api/client";
import {ROLES} from "@/features/settings/roles";

import {POLICY_KINDS} from "./policy-text";

type Change = Schema<"ProposalChange">;

const HIDDEN_SCOPE = "a scope you cannot see";

/** Looks up names the reader can see. Each returns undefined for something hidden or already removed. */
export interface Directory {
    readonly nameScope: (scopeId: string | undefined) => string | undefined;
    /** Names a scope as somewhere to move into, where the root is the workspace rather than everything in it. */
    readonly nameContainer: (scopeId: string | undefined) => string | undefined;
    readonly nameSubject: (subjectId: string | undefined) => string | undefined;
    readonly findPolicy: (policyId: string | undefined) => Schema<"Policy"> | undefined;
    readonly findGrant: (grantId: string | undefined) => Schema<"Grant"> | undefined;
}

function describeRetention(days: number | undefined): string {
    return days === undefined ? "Keep audit records for good" : `Keep audit records for ${days} days`;
}

/** Names an administrative change as an instruction, so it reads the same in a list, a heading, and a dialog. */
export function describeChange(change: Change, directory: Directory): string {
    const {action, resourceId, policy, grant, parentId, retention} = change;
    const {nameScope, nameContainer, nameSubject, findPolicy, findGrant} = directory;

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
            return grant === undefined
                ? "Grant access"
                : `Make ${nameSubject(grant.subjectId) ?? `a ${grant.subjectKind === "token" ? "token" : "person"}`} `
                    + `${ROLES[grant.role].label.toLowerCase()} on ${nameScope(grant.scopeId) ?? HIDDEN_SCOPE}`;
        case "grant.delete": {
            const held: Schema<"Grant"> | undefined = findGrant(resourceId);

            return held === undefined
                ? "Remove a grant"
                : `Remove ${held.subject.name}'s ${ROLES[held.role].label.toLowerCase()} access on `
                    + (nameScope(held.scopeId) ?? HIDDEN_SCOPE);
        }
        case "member.delete":
            return `Remove ${nameSubject(resourceId) ?? "a member"} from the workspace`;
        case "scope.move":
            return `Move ${nameScope(resourceId) ?? "a scope"} into ${nameContainer(parentId) ?? HIDDEN_SCOPE}`;
        case "retention.update":
            return describeRetention(retention?.days);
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
export function readDemand(change: Change, {findPolicy, findGrant}: Directory): Demand {
    const {action, resourceId, policy, grant} = change;

    switch (action) {
        case "policy.create":
            return {permission: "policy.manage", place: pickPlace(policy)};
        case "policy.update":
        case "policy.delete":
            return {permission: "policy.manage", place: pickPlace(findPolicy(resourceId))};
        case "grant.create":
            return {permission: "access.manage", place: pickPlace(grant)};
        case "grant.delete":
            return {permission: "access.manage", place: pickPlace(findGrant(resourceId))};
        case "member.delete":
            return {permission: "access.manage", place: {}};
        case "scope.move":
            return {permission: "scope.manage", place: {scopeId: resourceId}};
        case "retention.update":
            return {permission: "policy.manage", place: {}};
    }
}
