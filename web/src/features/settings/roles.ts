import type {Permission} from "@/api/access";
import type {Schema} from "@/api/client";

type Role = Schema<"Role">;

interface RoleText {
    readonly label: string;
    readonly detail: string;
}

/** From least to most access, each including the ones before it. Auditor stands apart. */
export const ROLES: Readonly<Record<Exclude<Role, "custom">, RoleText>> = {
    viewer: {label: "Viewer", detail: "Reads configuration, releases, instances, and secret names."},
    developer: {label: "Developer", detail: "Also edits, reviews, and publishes configuration, and creates releases."},
    operator: {
        label: "Operator",
        detail: "Also deploys, scales, starts, stops, and restarts, and writes secret values.",
    },
    admin: {
        label: "Administrator",
        detail: "Also reveals and declassifies secrets and manages access, policies, environments, agents, and scopes.",
    },
    auditor: {label: "Auditor", detail: "Reads configuration and the activity log, and changes nothing."},
};

/** Names a role within a sentence. A custom role keeps the capitals its author gave it. */
export function nameRole(role: Role, name: string | undefined): string {
    return role === "custom" ? name ?? "custom" : ROLES[role].label.toLowerCase();
}

/** Names a role on its own. */
export function labelRole(role: Role, name: string | undefined): string {
    return role === "custom" ? name ?? "Custom role" : ROLES[role].label;
}

interface PermissionGroup {
    readonly label: string;
    readonly items: readonly (readonly [Permission, string])[];
}

/** Every permission that decides something today, in the order somebody would think about them. */
export const PERMISSION_GROUPS: readonly PermissionGroup[] = [
    {
        label: "Configuration",
        items: [
            ["config.read", "Read configuration"],
            ["config.write", "Edit drafts"],
            ["config.publish", "Publish drafts"],
            ["config.enforce", "Change mandatory configuration"],
        ],
    },
    {
        label: "Running",
        items: [
            ["release.read", "Read releases"],
            ["release.create", "Create releases"],
            ["deployment.create", "Deploy and roll back"],
            ["target.write", "Change replicas and placement"],
            ["instance.read", "Read instances"],
            ["instance.control", "Start, stop, and restart instances"],
            ["operation.read", "Read operations"],
        ],
    },
    {
        label: "Consoles and files",
        items: [
            ["console.read", "Read consoles"],
            ["console.write", "Send console commands"],
            ["file.read", "Read live files"],
            ["file.write", "Change live files"],
        ],
    },
    {
        label: "Secrets",
        items: [
            ["secret.read", "Read secret names"],
            ["secret.use", "Reference secrets in configuration"],
            ["secret.write", "Write secret values"],
            ["secret.reveal", "Reveal secret values"],
            ["secret.declassify", "Allow protected values in ordinary configuration"],
        ],
    },
    {
        label: "Datastores",
        items: [
            ["datastore.use", "Use datastores and their outputs"],
            ["datastore.reveal", "Reveal datastore output values"],
            ["datastore.create", "Register, configure, and rotate datastores"],
            ["datastore.destroy", "Remove datastores and run destroying driver actions"],
        ],
    },
    {
        label: "Governance",
        items: [
            ["proposal.review", "Approve and reject changes"],
            ["policy.manage", "Manage policies"],
            ["governance.override", "Override approval requirements"],
            ["audit.read", "Read the activity log"],
        ],
    },
    {
        label: "Administration",
        items: [
            ["access.manage", "Manage members, roles, and grants"],
            ["token.manage", "Manage API tokens"],
            ["scope.manage", "Manage groups and applications"],
            ["group.manage", "Manage what groups include"],
            ["environment.manage", "Manage environments"],
            ["agent.read", "Read agents"],
            ["agent.manage", "Manage agents"],
            ["workspace.manage", "Change workspace settings, panel connections, and import profiles"],
        ],
    },
];

const LABELS: ReadonlyMap<string, string> = new Map(PERMISSION_GROUPS.flatMap(group => group.items));

/** Permissions for work that Runtime cannot do yet keep the name the API gives them. */
export function labelPermission(permission: Permission): string {
    return LABELS.get(permission) ?? permission;
}
