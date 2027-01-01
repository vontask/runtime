import type {Permission} from "@/api/access";
import type {IconName} from "@/ui/icon";

interface Area {
    readonly to:
        | "/$workspace"
        | "/$workspace/changes"
        | "/$workspace/loop"
        | "/$workspace/deployments"
        | "/$workspace/workflows"
        | "/$workspace/instances"
        | "/$workspace/monitoring"
        | "/$workspace/agents"
        | "/$workspace/secrets"
        | "/$workspace/templates"
        | "/$workspace/panels"
        | "/$workspace/datastores"
        | "/$workspace/assets"
        | "/$workspace/backups"
        | "/$workspace/transfers"
        | "/$workspace/activity"
        | "/$workspace/extensions"
        | "/$workspace/access"
        | "/$workspace/settings";
    readonly icon: IconName;
    readonly label: string;
    /** The area is hidden from someone who holds this permission nowhere. */
    readonly needs?: Permission;
    /** The area is shown to someone who holds any one of these permissions somewhere. */
    readonly needsAny?: readonly Permission[];
    /** First path segments of pages that belong to the area but have an address of their own. */
    readonly pages?: readonly string[];
}

/** Data stays on a machine after its instance is gone, so it is listed beside the instances. */
const INSTANCE_PAGES: readonly string[] = ["retained-data", "bulk-operations"];

const CHANGE_PAGES: readonly string[] = ["drafts", "proposals", "revisions"];

export const AREAS: readonly Area[] = [
    {to: "/$workspace", icon: "overview", label: "Overview"},
    {to: "/$workspace/changes", icon: "draft", label: "Changes", needs: "config.read", pages: CHANGE_PAGES},
    {to: "/$workspace/loop", icon: "loop", label: "Loop", needs: "config.read"},
    {to: "/$workspace/deployments", icon: "deployment", label: "Deployments", needs: "operation.read"},
    {
        to: "/$workspace/workflows",
        icon: "workflow",
        label: "Workflows",
        needs: "schedule.manage",
        pages: ["workflow-runs"],
    },
    {to: "/$workspace/instances", icon: "instance", label: "Instances", needs: "instance.read", pages: INSTANCE_PAGES},
    {to: "/$workspace/monitoring", icon: "capacity", label: "Monitoring", needs: "instance.read"},
    {to: "/$workspace/agents", icon: "agent", label: "Agents", needs: "agent.read"},
    {to: "/$workspace/secrets", icon: "secret", label: "Secrets", needs: "secret.read"},
    {to: "/$workspace/templates", icon: "template", label: "Templates", needs: "config.read"},
    {
        to: "/$workspace/panels",
        icon: "download",
        label: "Panel imports",
        needsAny: ["config.read", "workspace.manage"],
        pages: ["panels"],
    },
    {to: "/$workspace/datastores", icon: "database", label: "Datastores", needs: "datastore.use"},
    {to: "/$workspace/assets", icon: "asset", label: "Assets", needs: "config.read"},
    {to: "/$workspace/backups", icon: "archive", label: "Backups", needs: "backup.read"},
    {to: "/$workspace/transfers", icon: "transfer", label: "Transfers"},
    {to: "/$workspace/activity", icon: "activity", label: "Activity", needs: "audit.read"},
    {to: "/$workspace/extensions", icon: "template", label: "Plugins", needs: "config.read", pages: ["extensions"]},
    {to: "/$workspace/access", icon: "member", label: "Access", needsAny: ["access.manage", "audit.read"]},
    {
        to: "/$workspace/settings", icon: "settings", label: "Settings",
        pages: ["policies", "mirror-recoveries", "updates"],
    },
];
