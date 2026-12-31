import type {Schema} from "@/api/client";

interface RoleText {
    readonly label: string;
    readonly detail: string;
}

/** From least to most access, each including the ones before it. Auditor stands apart. */
export const ROLES: Readonly<Record<Schema<"Role">, RoleText>> = {
    viewer: {label: "Viewer", detail: "Reads configuration, releases, instances, and secret names."},
    developer: {label: "Developer", detail: "Also edits, reviews, and publishes configuration, and creates releases."},
    operator: {
        label: "Operator",
        detail: "Also deploys, scales, starts, stops, and restarts, and writes secret values.",
    },
    admin: {
        label: "Administrator",
        detail: "Also reveals secrets and manages access, policies, environments, agents, and scopes.",
    },
    auditor: {label: "Auditor", detail: "Reads configuration and the activity log, and changes nothing."},
};
