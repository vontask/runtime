import type {Schema} from "@/api/client";
import type {ScopeTree} from "@/api/access";
import {formatBytes} from "@/features/configuration/layers";

export const QUOTA_RESOURCES: readonly Schema<"QuotaResource">[] = [
    "instances", "backups", "backup_bytes", "applications", "environments", "groups", "templates",
    "assets", "asset_bytes", "datastores", "workflows",
];

const LABELS: Readonly<Record<Schema<"QuotaResource">, string>> = {
    instances: "Instances",
    backups: "Backups",
    backup_bytes: "Backup storage",
    applications: "Applications",
    environments: "Environments",
    groups: "Groups",
    templates: "Templates",
    assets: "Assets",
    asset_bytes: "Asset storage",
    datastores: "Datastores",
    workflows: "Workflows",
};

export function quotaResourceLabel(resource: Schema<"QuotaResource">): string {
    return LABELS[resource];
}

export function quotaValue(unit: Schema<"QuotaUnit">, value: number): string {
    if (unit === "bytes") {
        return formatBytes(value);
    }

    return String(value);
}

export function quotaScope(path: string): string {
    return path === "" || path === "/" ? "/" : path;
}

export function quotaPrincipal(
    kind: Schema<"QuotaPrincipalKind"> | undefined,
    id: string | undefined,
    name: string | undefined,
): string {
    if (kind === undefined || id === undefined) {
        return "Everyone";
    }

    return `${kind === "user" ? "User" : "Token"} ${name ?? id}`;
}

/** Every scope ordered parents first, then by address. */
export function scopeOptions(tree: ScopeTree): readonly Schema<"Scope">[] {
    return [...tree.nodes.values()]
        .sort((first, second) => first.depth - second.depth || first.scope.path.localeCompare(second.scope.path))
        .map(node => node.scope);
}
