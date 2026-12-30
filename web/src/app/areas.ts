import type {Permission} from "@/api/access";
import type {IconName} from "@/ui/icon";

interface Area {
    readonly to:
        | "/$workspace"
        | "/$workspace/changes"
        | "/$workspace/deployments"
        | "/$workspace/instances"
        | "/$workspace/agents"
        | "/$workspace/secrets"
        | "/$workspace/activity"
        | "/$workspace/settings";
    readonly icon: IconName;
    readonly label: string;
    /** The area is hidden from someone who holds this permission nowhere. */
    readonly needs?: Permission;
}

export const AREAS: readonly Area[] = [
    {to: "/$workspace", icon: "overview", label: "Overview"},
    {to: "/$workspace/changes", icon: "draft", label: "Changes", needs: "config.read"},
    {to: "/$workspace/deployments", icon: "deployment", label: "Deployments", needs: "operation.read"},
    {to: "/$workspace/instances", icon: "instance", label: "Instances", needs: "instance.read"},
    {to: "/$workspace/agents", icon: "agent", label: "Agents", needs: "agent.read"},
    {to: "/$workspace/secrets", icon: "secret", label: "Secrets", needs: "secret.read"},
    {to: "/$workspace/activity", icon: "activity", label: "Activity", needs: "audit.read"},
    {to: "/$workspace/settings", icon: "settings", label: "Settings"},
];
