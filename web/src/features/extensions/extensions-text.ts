import type {Schema} from "@/api/client";

export const EXPERIMENTAL_TEXT = "Extensions are experimental. The v0alpha1 extension interface carries no "
    + "compatibility guarantee, and a package may stop working after a Runtime update.";

interface PermissionText {
    readonly label: string;
    readonly description: string;
    readonly sensitive: boolean;
}

const PERMISSIONS: Readonly<Record<string, PermissionText>> = {
    "config.read": {
        label: "Read configuration",
        description: "Read configuration entries, scopes and effective values.",
        sensitive: false,
    },
    "release.read": {
        label: "Read releases",
        description: "Read releases and their manifests.",
        sensitive: false,
    },
    "instance.read": {
        label: "Read instances",
        description: "See instances, their state and their measured use.",
        sensitive: false,
    },
    "operation.read": {
        label: "Read operations",
        description: "Read deployments, operations and their output.",
        sensitive: false,
    },
    "agent.read": {
        label: "Read agents",
        description: "See enrolled agents and their capacity.",
        sensitive: false,
    },
    "secret.read": {
        label: "See which secrets exist",
        description: "List secret names and where they are used. Values stay hidden.",
        sensitive: true,
    },
    "secret.use": {
        label: "Use secrets",
        description: "Use stored secret values in deployments without seeing them.",
        sensitive: true,
    },
    "secret.declassify": {
        label: "Reveal secret values",
        description: "Turn a secret into a readable value.",
        sensitive: true,
    },
    "config.write": {
        label: "Edit drafts",
        description: "Change drafts and configuration entries.",
        sensitive: true,
    },
    "config.publish": {
        label: "Publish configuration",
        description: "Publish drafts so that releases and deployments use them.",
        sensitive: true,
    },
    "release.create": {
        label: "Create releases",
        description: "Create releases from published configuration.",
        sensitive: true,
    },
    "deployment.create": {
        label: "Start deployments",
        description: "Deploy releases to instances.",
        sensitive: true,
    },
    "target.write": {
        label: "Change deployment targets",
        description: "Change which instances a deployment targets.",
        sensitive: true,
    },
    "instance.control": {
        label: "Control instances",
        description: "Start, stop, restart, reinstall or move instances.",
        sensitive: true,
    },
    "secret.write": {
        label: "Create and replace secrets",
        description: "Write secret values and replace existing ones.",
        sensitive: true,
    },
    "secret.reveal": {
        label: "Reveal secret values",
        description: "Read the plain text of stored secrets.",
        sensitive: true,
    },
    "access.manage": {
        label: "Manage access",
        description: "Grant and remove roles for people.",
        sensitive: true,
    },
    "token.manage": {
        label: "Manage API tokens",
        description: "Create and revoke API tokens.",
        sensitive: true,
    },
    "workspace.manage": {
        label: "Manage the workspace",
        description: "Change workspace settings and rename or archive it.",
        sensitive: true,
    },
    "environment.manage": {
        label: "Manage environments",
        description: "Create, change and remove environments.",
        sensitive: true,
    },
    "agent.manage": {
        label: "Manage agents",
        description: "Enrol agents and change their settings.",
        sensitive: true,
    },
    "scope.manage": {
        label: "Manage scopes",
        description: "Create, move and change groups and applications.",
        sensitive: true,
    },
    "audit.read": {
        label: "Read activity",
        description: "Read the audit log and its integrity records.",
        sensitive: false,
    },
    "proposal.review": {
        label: "Review proposals",
        description: "Approve or reject proposals that ask for review.",
        sensitive: true,
    },
    "policy.manage": {
        label: "Manage policies",
        description: "Change approval, loop and credential policies.",
        sensitive: true,
    },
    "governance.override": {
        label: "Override governance",
        description: "Skip approval requirements with an emergency override.",
        sensitive: true,
    },
    "config.enforce": {
        label: "Enforce configuration",
        description: "Write configuration back to managed files and instances.",
        sensitive: true,
    },
    "console.read": {
        label: "Read consoles",
        description: "Read live console output and command history.",
        sensitive: false,
    },
    "console.write": {
        label: "Send console commands",
        description: "Send commands to a running application.",
        sensitive: true,
    },
    "file.read": {
        label: "Read files",
        description: "Read files of instances.",
        sensitive: false,
    },
    "file.write": {
        label: "Change files",
        description: "Create, change, move and delete files of instances.",
        sensitive: true,
    },
    "backup.read": {
        label: "Read backups",
        description: "List backups and their contents.",
        sensitive: false,
    },
    "backup.create": {
        label: "Create backups",
        description: "Start backups of instances.",
        sensitive: false,
    },
    "backup.restore": {
        label: "Restore backups",
        description: "Restore a backup over an instance.",
        sensitive: true,
    },
    "backup.delete": {
        label: "Delete backups",
        description: "Permanently delete backups and retained data.",
        sensitive: true,
    },
    "schedule.manage": {
        label: "Manage schedules",
        description: "Create, change and run scheduled workflows.",
        sensitive: true,
    },
    "datastore.use": {
        label: "Use datastores",
        description: "Run datastore operations and request outputs.",
        sensitive: false,
    },
    "datastore.reveal": {
        label: "Reveal datastore outputs",
        description: "Reveal outputs that are marked secret.",
        sensitive: true,
    },
    "datastore.create": {
        label: "Register datastores",
        description: "Register new datastores and their drivers.",
        sensitive: true,
    },
    "datastore.destroy": {
        label: "Remove datastores",
        description: "Remove datastores and destroy their records.",
        sensitive: true,
    },
    "group.manage": {
        label: "Manage groups",
        description: "Change groups and what they include.",
        sensitive: true,
    },
};

export function permissionText(name: string): PermissionText {
    return PERMISSIONS[name] ?? {
        label: name,
        description: "An access permission this version of Runtime does not describe.",
        sensitive: true,
    };
}

export function formatBytes(bytes: number): string {
    if (bytes < 1024) {
        return `${bytes} B`;
    }

    const units: readonly string[] = ["KiB", "MiB", "GiB"];

    let value: number = bytes / 1024;
    let unit: number = 0;

    while (value >= 1024 && unit < units.length - 1) {
        value /= 1024;
        unit += 1;
    }

    return `${value >= 10 ? value.toFixed(0) : value.toFixed(1)} ${units[unit]}`;
}

export function trustLabel(signature: Schema<"ExtensionSignatureInfo">): string {
    if (!signature.signed) {
        return "Unsigned";
    }

    return signature.trusted ? "Signed by a trusted key" : "Signed by an untrusted key";
}

export function describeUse(use: Schema<"ExtensionVersionUse">): string {
    switch (use.kind) {
        case "active_theme":
            return "Active theme for the installation";
        case "activation":
            return `Activated in a workspace${use.detail === undefined ? "" : ` (${use.detail})`}`;
        case "dependency":
            return `Required as a dependency${use.detail === undefined ? "" : ` by ${use.detail}`}`;
        default:
            return use.detail ?? use.name;
    }
}

export function kindLabel(kind: Schema<"ExtensionKind">): string {
    return kind === "theme" ? "Theme" : "Plugin";
}

export function clockTime(value: string | undefined): string {
    if (value === undefined) {
        return "Unknown time";
    }

    return new Intl.DateTimeFormat("en-AU", {
        day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit",
    }).format(new Date(value));
}
