import type {Schema} from "@/api/client";
import {labelPermission, labelRole} from "@/features/settings/roles";

type AccessTarget = Schema<"AccessTarget">;
type AccessReason = Schema<"AccessReason">;
type AccessMembership = Schema<"AccessMembership">;
type Permission = Schema<"Permission">;

/** The path of a scope target, or its name when it has none. */
export function targetLabel(target: AccessTarget): string {
    return target.path !== undefined && target.path !== "" ? target.path : target.name;
}

export function joiningPermissions(permissions: readonly Permission[]): string {
    return permissions.length === 0 ? "No effective permissions" : permissions.join(", ");
}

/** The same permissions in the words the role editor uses. */
export function summarisePermissions(permissions: readonly Permission[]): string {
    return permissions.length === 0 ? "Nothing" : permissions.map(labelPermission).join(", ");
}

/** One line that names the grant behind a reason, its origin, and whether it takes effect. */
export function describeReason(reason: AccessReason, placeName?: string): string {
    const role = labelRole(reason.role, reason.roleName);
    const origin = reason.origin === "mapped" ? "from an identity provider's group" : "direct";

    const place = placeName !== undefined
        ? `on ${placeName}`
        : reason.scope === undefined
            ? "on this instance"
            : reason.scope.kind === "root" ? "at the workspace root" : `on ${reason.scope.path || reason.scope.name}`;

    const effect = reason.effect === "waiting"
        ? "waits for approval"
        : reason.effect === "no_effect"
            ? "has no effect"
            : reason.effect === "rejected"
                ? "was rejected"
                : "takes effect";

    const included = reason.included === undefined || reason.included === "none"
        ? ""
        : ` (${reason.included} for included members)`;

    return `${role} ${place}, ${origin}, ${effect}${included}`;
}

/** A shortest membership path, with the direct cause at its end. */
export function describeMembership(membership: AccessMembership): string {
    const route = membership.path.map(step => step.kind === "root" ? "workspace root" : step.name).join(" → ");

    return `${route} (${membership.cause})`;
}

/** Explains waiting grants as a hint beside a finding without effective permissions. */
export function waitingReason(reason: AccessReason): boolean {
    return reason.effect === "waiting" || reason.effect === "rejected";
}
