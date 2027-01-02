import {Link, Navigate, useParams} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {findTopic, type SettingsTopic} from "@/app/settings-map";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {BrandingPanel} from "@/features/branding/branding-panel";
import {ExtensionsPanel} from "@/features/extensions/extensions-panel";
import {PolicyPanel} from "@/features/governance/policy-panel";
import {MirrorPanel} from "@/features/mirror/mirror-panel";
import {QuotaPage} from "@/features/quotas/quota-page";
import {RecoveryPanel} from "@/features/recovery/recovery-panel";
import {UpdatesPanel} from "@/features/updates/updates-panel";
import {buttonClass} from "@/ui/button";
import {Empty} from "@/ui/notice";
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

type PanelView = () => ReactElement | null;

/** The content of each page. `app/settings-map.ts` decides its name, its place, and who may open it. */
const VIEWS: Readonly<Record<string, PanelView>> = {
    environments: EnvironmentPanel,
    members: MemberPanel,
    roles: RolePanel,
    tokens: TokenPanel,
    policies: PolicyPanel,
    quotas: QuotaPage,
    registries: RegistryPanel,
    imports: ImportPanel,
    mirror: MirrorPanel,
    retention: RetentionPanel,
    archive: ArchivePanel,
    workspace: GeneralPanel,
    branding: BrandingPanel,
    extensions: ExtensionsPanel,
    providers: ProviderPanel,
    users: UserPanel,
    keys: KeyPanel,
    recovery: RecoveryPanel,
    updates: UpdatesPanel,
    account: AccountPanel,
};

export function SettingsPage(): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {section = ""} = useParams({strict: false});
    const topic: SettingsTopic | undefined = findTopic("settings", section);
    const View: PanelView | undefined = VIEWS[section];

    if (section === "") {
        return (
            <Navigate
                to="/$workspace/settings/$section"
                params={{workspace: workspace.slug, section: "environments"}}
                search={previous => ({env: previous.env})}
                replace
            />
        );
    }

    const onward: ReactElement = (
        <Link
            to="/$workspace/settings/$section"
            params={{workspace: workspace.slug, section: "environments"}}
            search={previous => ({env: previous.env})}
            className={buttonClass()}
        >
            Open environments
        </Link>
    );

    if (View === undefined || topic === undefined) {
        return (
            <Page title="Page not found">
                <Empty title="There is no settings page at this address" action={onward}>
                    Check the address, or choose a page from the settings list.
                </Empty>
            </Page>
        );
    }

    if (!topic.allowed(workspace)) {
        return (
            <Page title={topic.label}>
                <Empty title={`You don't have access to ${topic.label}`} action={onward}>
                    Ask a workspace administrator to give you access.
                </Empty>
            </Page>
        );
    }

    return <Page title={topic.label}><View /></Page>;
}
