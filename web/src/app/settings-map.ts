import type {Workspace} from "./workspace";

export type SettingsAddress =
    | "/$workspace/settings/$section"
    | "/$workspace/access"
    | "/$workspace/panels"
    | "/$workspace/extensions";

export interface SettingsTopic {
    readonly key: string;
    readonly label: string;
    /** Tells pages with similar names apart. */
    readonly note?: string;
    readonly allowed: (workspace: Workspace) => boolean;
    /** Set for a page that has an address of its own instead of one below `settings`. */
    readonly to?: SettingsAddress;
    /** First path segments of further pages that belong to this one. */
    readonly pages?: readonly string[];
}

interface TopicGroup {
    readonly label: string;
    readonly topics: readonly SettingsTopic[];
}

/** Pages about the installation, which no role in a workspace opens. */
function administers({principal}: Workspace): boolean {
    return principal.user?.administrator === true;
}

const SETTINGS: readonly TopicGroup[] = [
    {
        label: "Workspace",
        topics: [
            {key: "workspace", label: "General", allowed: ({can}) => can("workspace.manage")},
            {key: "environments", label: "Environments", allowed: () => true},
            {key: "policies", label: "Policies", allowed: ({holds}) => holds("config.read"), pages: ["policies"]},
            {key: "quotas", label: "Quotas", allowed: ({holds}) => holds("policy.manage")},
            {key: "retention", label: "Retention", allowed: ({can}) => can("config.read")},
            {key: "archive", label: "Archive", allowed: ({holds}) => holds("config.read")},
        ],
    },
    {
        label: "People and access",
        topics: [
            {key: "members", label: "Members", allowed: ({holds}) => holds("access.manage")},
            {key: "roles", label: "Roles", allowed: ({holds}) => holds("access.manage")},
            {
                key: "access",
                label: "Access review",
                allowed: ({holds}) => holds("access.manage") || holds("audit.read"),
                to: "/$workspace/access",
                pages: ["access"],
            },
            {key: "tokens", label: "API tokens", allowed: ({can}) => can("token.manage")},
        ],
    },
    {
        label: "Integrations",
        topics: [
            {key: "registries", label: "Image registries", allowed: ({can}) => can("secret.read")},
            {
                key: "mirror",
                label: "Git mirror",
                allowed: ({can}) => can("config.read"),
                pages: ["mirror-recoveries"],
            },
            {
                key: "panels",
                label: "Panel imports",
                note: "Servers from Pterodactyl or Pelican",
                allowed: ({holds}) => holds("config.read") || holds("workspace.manage"),
                to: "/$workspace/panels",
                pages: ["panels"],
            },
            {
                key: "imports",
                label: "Import profiles",
                note: "Storage that imports read from",
                allowed: ({can}) => can("workspace.manage"),
            },
            {
                key: "plugins",
                label: "Plugins",
                note: "Active in this workspace",
                allowed: ({holds}) => holds("config.read"),
                to: "/$workspace/extensions",
                pages: ["extensions"],
            },
        ],
    },
    {
        label: "Installation",
        topics: [
            {key: "branding", label: "Branding", allowed: administers},
            {
                key: "extensions",
                label: "Extension packages",
                note: "Installed plugins and themes",
                allowed: administers,
            },
            {key: "providers", label: "Identity providers", allowed: administers},
            {key: "users", label: "User accounts", allowed: administers},
            {key: "keys", label: "Encryption keys", allowed: administers},
            {key: "recovery", label: "Runtime backups", allowed: administers},
            {key: "updates", label: "Updates", allowed: administers, pages: ["updates"]},
        ],
    },
    {
        label: "You",
        topics: [{key: "account", label: "Account", allowed: ({principal}) => principal.kind === "user"}],
    },
];

/** The settings pages that somebody can open, in their groups. */
export function listSettings(workspace: Workspace): readonly TopicGroup[] {
    return SETTINGS
        .map(({label, topics}) => ({label, topics: topics.filter(topic => topic.allowed(workspace))}))
        .filter(({topics}) => topics.length > 0);
}

/** The settings page that an address belongs to, from its first segment and the section below `settings`. */
export function findTopic(segment: string, section: string | undefined): SettingsTopic | undefined {
    return SETTINGS.flatMap(({topics}) => topics).find(topic => segment === "settings"
        ? topic.to === undefined && topic.key === section
        : topic.pages?.includes(segment) === true);
}
