import type {Permission} from "@/api/access";
import type {IconName} from "@/ui/icon";

import type {Workspace} from "./workspace";

export interface Section {
    readonly to:
        | "/$workspace"
        | "/$workspace/instances"
        | "/$workspace/monitoring"
        | "/$workspace/bulk-operations"
        | "/$workspace/retained-data"
        | "/$workspace/applications"
        | "/$workspace/templates"
        | "/$workspace/secrets"
        | "/$workspace/assets"
        | "/$workspace/changes"
        | "/$workspace/loop"
        | "/$workspace/deployments"
        | "/$workspace/workflows"
        | "/$workspace/agents"
        | "/$workspace/datastores"
        | "/$workspace/backups"
        | "/$workspace/transfers"
        | "/$workspace/activity"
        | "/$workspace/settings";
    readonly label: string;
    /** First path segments of its pages. The section is current on all of them. */
    readonly pages: readonly string[];
    /** The section is hidden from someone who holds this permission nowhere. */
    readonly needs?: Permission;
}

export interface Area {
    readonly label: string;
    readonly icon: IconName;
    readonly sections: readonly Section[];
}

/** The navigation of a workspace, as `+docs/interface-design.md` describes it. An area opens on its first section. */
export const AREAS: readonly Area[] = [
    {
        label: "Overview",
        icon: "overview",
        sections: [{to: "/$workspace", label: "Overview", pages: [""]}],
    },
    {
        label: "Instances",
        icon: "instance",
        sections: [
            {to: "/$workspace/instances", label: "All instances", pages: ["instances"], needs: "instance.read"},
            {to: "/$workspace/monitoring", label: "Monitoring", pages: ["monitoring"], needs: "instance.read"},
            {
                to: "/$workspace/bulk-operations",
                label: "Bulk actions",
                pages: ["bulk-operations"],
                needs: "instance.read",
            },
            {to: "/$workspace/retained-data", label: "Retained data", pages: ["retained-data"], needs: "instance.read"},
        ],
    },
    {
        label: "Applications",
        icon: "application",
        sections: [
            {to: "/$workspace/applications", label: "All applications", pages: ["applications", "scopes"]},
            {to: "/$workspace/templates", label: "Templates", pages: ["templates"], needs: "config.read"},
            {to: "/$workspace/secrets", label: "Secrets", pages: ["secrets"], needs: "secret.read"},
            {to: "/$workspace/assets", label: "Assets", pages: ["assets"], needs: "config.read"},
        ],
    },
    {
        label: "Changes",
        icon: "draft",
        sections: [
            {
                to: "/$workspace/changes",
                label: "Drafts and history",
                pages: ["changes", "drafts", "proposals", "revisions"],
                needs: "config.read",
            },
            {to: "/$workspace/loop", label: "Live changes", pages: ["loop"], needs: "config.read"},
        ],
    },
    {
        label: "Deployments",
        icon: "deployment",
        sections: [
            {
                to: "/$workspace/deployments",
                label: "All deployments",
                pages: ["deployments", "operations", "releases"],
                needs: "operation.read",
            },
            {
                to: "/$workspace/workflows",
                label: "Workflows",
                pages: ["workflows", "workflow-runs"],
                needs: "schedule.manage",
            },
        ],
    },
    {
        label: "Infrastructure",
        icon: "agent",
        sections: [
            {to: "/$workspace/agents", label: "Machines", pages: ["agents"], needs: "agent.read"},
            {to: "/$workspace/datastores", label: "Databases", pages: ["datastores"], needs: "datastore.use"},
            {to: "/$workspace/backups", label: "Backups", pages: ["backups"], needs: "backup.read"},
            {to: "/$workspace/transfers", label: "Transfers", pages: ["transfers"]},
        ],
    },
    {
        label: "Activity",
        icon: "activity",
        sections: [{to: "/$workspace/activity", label: "Activity", pages: ["activity"], needs: "audit.read"}],
    },
    {
        label: "Settings",
        icon: "settings",
        sections: [{
            to: "/$workspace/settings",
            label: "Settings",
            pages: ["settings", "access", "panels", "extensions", "policies", "mirror-recoveries", "updates"],
        }],
    },
];

/** The areas and sections that somebody can use. An area without any is left out. */
export function listAreas({holds}: Pick<Workspace, "holds">): readonly Area[] {
    return AREAS
        .map(area => ({
            ...area,
            sections: area.sections.filter(({needs}) => needs === undefined || holds(needs)),
        }))
        .filter(({sections}) => sections.length > 0);
}

export interface Place {
    readonly area: Area;
    readonly section: Section;
}

/** Where a page belongs, from the first segment of its address after the workspace. */
export function findPlace(segment: string): Place | undefined {
    for (const area of AREAS) {
        const section: Section | undefined = area.sections.find(({pages}) => pages.includes(segment));

        if (section !== undefined) {
            return {area, section};
        }
    }

    return undefined;
}
