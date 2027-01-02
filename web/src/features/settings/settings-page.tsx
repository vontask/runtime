import {Navigate, useParams} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {useWorkspace, type Workspace} from "@/app/workspace";
import {BrandingPanel} from "@/features/branding/branding-panel";
import {ExtensionsPanel} from "@/features/extensions/extensions-panel";
import {PolicyPanel} from "@/features/governance/policy-panel";
import {MirrorPanel} from "@/features/mirror/mirror-panel";
import {QuotaPage} from "@/features/quotas/quota-page";
import {RecoveryPanel} from "@/features/recovery/recovery-panel";
import {UpdatesPanel} from "@/features/updates/updates-panel";
import {ViewTabs} from "@/ui/view-tabs";
import {Page} from "@/ui/page";

import {AccountPanel} from "./account-panel";
import {ArchivePanel} from "./archive-panel";
import {EnvironmentPanel} from "./environment-panel";
import {GeneralPanel} from "./general-panel";
import {ImportPanel} from "./import-panel";
import {KeyPanel} from "./key-panel";
import {MemberPanel} from "./member-panel";
import {ProviderPanel} from "./provider-panel";
import {RegistryPanel} from "./registry-panel";
import {RetentionPanel} from "./retention-panel";
import {RolePanel} from "./role-panel";
import {TokenPanel} from "./token-panel";
import {UserPanel} from "./user-panel";

interface Panel {
    readonly key: string;
    readonly label: string;
    readonly view: () => ReactElement | null;
    readonly allowed: (workspace: Workspace) => boolean;
}

/** Screens about the installation, which no workspace grant opens. */
function administers({principal}: Workspace): boolean {
    return principal.user?.administrator === true;
}

const PANELS: readonly Panel[] = [
    {key: "environments", label: "Environments", view: EnvironmentPanel, allowed: () => true},
    {key: "members", label: "Members", view: MemberPanel, allowed: ({holds}) => holds("access.manage")},
    {key: "roles", label: "Roles", view: RolePanel, allowed: ({holds}) => holds("access.manage")},
    {key: "tokens", label: "API tokens", view: TokenPanel, allowed: ({can}) => can("token.manage")},
    {key: "policies", label: "Policies", view: PolicyPanel, allowed: ({holds}) => holds("config.read")},
    {key: "quotas", label: "Quotas", view: QuotaPage, allowed: ({holds}) => holds("policy.manage")},
    {key: "registries", label: "Image registries", view: RegistryPanel, allowed: ({can}) => can("secret.read")},
    {key: "imports", label: "Import profiles", view: ImportPanel, allowed: ({can}) => can("workspace.manage")},
    {key: "mirror", label: "Git mirror", view: MirrorPanel, allowed: ({can}) => can("config.read")},
    {key: "retention", label: "Retention", view: RetentionPanel, allowed: ({can}) => can("config.read")},
    {key: "archive", label: "Archive", view: ArchivePanel, allowed: ({holds}) => holds("config.read")},
    {key: "workspace", label: "Workspace", view: GeneralPanel, allowed: ({can}) => can("workspace.manage")},
    {key: "branding", label: "Branding", view: BrandingPanel, allowed: administers},
    {key: "extensions", label: "Extensions", view: ExtensionsPanel, allowed: administers},
    {key: "providers", label: "Identity providers", view: ProviderPanel, allowed: administers},
    {key: "users", label: "User accounts", view: UserPanel, allowed: administers},
    {key: "keys", label: "Encryption keys", view: KeyPanel, allowed: administers},
    {key: "recovery", label: "Runtime backups", view: RecoveryPanel, allowed: administers},
    {key: "updates", label: "Updates", view: UpdatesPanel, allowed: administers},
    {key: "account", label: "Account", view: AccountPanel, allowed: ({principal}) => principal.kind === "user"},
];

export function SettingsPage(): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {section} = useParams({strict: false});
    const panels: readonly Panel[] = PANELS.filter(panel => panel.allowed(workspace));
    const current: Panel | undefined = panels.find(panel => panel.key === section);

    if (current === undefined) {
        return (
            <Navigate
                to="/$workspace/settings/$section"
                params={{workspace: workspace.slug, section: "environments"}}
                search={previous => ({env: previous.env})}
                replace
            />
        );
    }

    const View = current.view;

    return (
        <Page
            title="Settings"
            tabs={(
                <ViewTabs
                    label="Settings"
                    tabs={panels.map(({key, label}) => ({
                        key,
                        label,
                        selected: key === current.key,
                        link: {to: "/$workspace/settings/$section", params: {workspace: workspace.slug, section: key}},
                    }))}
                />
            )}
        >
            <View />
        </Page>
    );
}
