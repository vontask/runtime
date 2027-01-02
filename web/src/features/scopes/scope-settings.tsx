import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {useWorkspace} from "@/app/workspace";
import {PolicyView} from "@/features/governance/policy-view";
import {Button} from "@/ui/button";
import {SettingRow, SettingsLayout, SettingsSection} from "@/ui/settings-layout";

import type {ScopeAction} from "./scope-actions";

interface SettingsProps {
    readonly node: ScopeNode;
    readonly page: "settings" | "policies";
    readonly onIntend: (action: ScopeAction) => void;
}

/** The settings of a group or application, in the layout that the workspace settings use. */
export function ScopeSettings({node, page, onIntend}: SettingsProps): ReactElement {
    const {slug, holds} = useWorkspace();
    const {id: scopeId, kind, name} = node.scope;
    // The workspace keeps its general settings in its own area, which leaves its policies here.
    const current = kind === "root" ? "policies" : page;

    const entries = [
        {key: "settings", label: "General", allowed: kind !== "root"},
        {key: "policies", label: "Policies", allowed: holds("config.read")},
    ] as const;

    return (
        <SettingsLayout
            label={`Settings of ${name}`}
            groups={[{
                label: kind === "application" ? "Application" : "Group",
                items: entries.filter(entry => entry.allowed).map(({key, label}) => ({
                    key,
                    label,
                    selected: key === current,
                    link: {
                        to: "/$workspace/scopes/$scopeId/$view",
                        params: {workspace: slug, scopeId, view: key},
                    },
                })),
            }]}
        >
            <div className="px-4 pt-4 sm:px-6">
                {current === "policies"
                    ? <PolicyView key={scopeId} node={node} />
                    : <General node={node} onIntend={onIntend} />}
            </div>
        </SettingsLayout>
    );
}

function General({node, onIntend}: Omit<SettingsProps, "page">): ReactElement {
    const {name: workspaceName, can, holds} = useWorkspace();
    const {id, kind, name} = node.scope;
    const manageable: boolean = can("scope.manage", {scopeId: id});
    const groupable: boolean = can("group.manage", {scopeId: id});
    const parent = node.parent?.scope;
    const vacant: boolean = kind === "group" && node.children.length === 0;

    return (
        <>
            <SettingsSection title="General">
                <SettingRow label="Name">
                    <span className="break-all">{name}</span>
                    {manageable && <Button small onClick={() => onIntend({kind: "edit", node})}>Rename</Button>}
                </SettingRow>
                <SettingRow label="Belongs to" note="Settings are inherited from here.">
                    <span>{parent === undefined || parent.kind === "root" ? workspaceName : parent.name}</span>
                    {manageable && <Button small onClick={() => onIntend({kind: "home", node})}>Move</Button>}
                </SettingRow>
                {holds("group.manage") && (
                    <SettingRow label="Other groups" note="Being in another group leaves the settings as they are.">
                        <Button small onClick={() => onIntend({kind: "include", node})}>Add to group</Button>
                    </SettingRow>
                )}
                {kind === "group" && groupable && (
                    <SettingRow label="Membership rule" note="Includes applications that match, as they appear.">
                        <Button small onClick={() => onIntend({kind: "rule", node})}>Include by rule</Button>
                    </SettingRow>
                )}
            </SettingsSection>
            {can("instance.control", {scopeId: id}) && (
                <SettingsSection title="Hold">
                    <SettingRow
                        label={`Hold ${name}`}
                        note="Keeps every instance stopped and refuses changes, while files and data stay."
                    >
                        <Button small icon="hold" onClick={() => onIntend({kind: "hold", node})}>Hold</Button>
                    </SettingRow>
                </SettingsSection>
            )}
            {(manageable || (vacant && groupable)) && (
                <SettingsSection title="Remove">
                    <SettingRow label={`Archive ${name}`} note="It can be restored from the archive.">
                        <Button small tone="danger" onClick={() => onIntend({kind: "archive", node})}>Archive</Button>
                    </SettingRow>
                </SettingsSection>
            )}
        </>
    );
}
