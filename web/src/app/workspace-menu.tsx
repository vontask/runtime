import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {BrandMark} from "@/features/branding/brand-image";
import {useBranding} from "@/features/branding/branding";
import {WorkspaceDialog} from "@/features/settings/workspace-dialog";
import {Icon} from "@/ui/icon";
import {Divider, Heading, Item, Menu} from "@/ui/menu";

import {useWorkspace} from "./workspace";

interface MenuProps {
    /** Shows the mark alone. */
    readonly compact?: boolean;
}

export function WorkspaceMenu({compact = false}: MenuProps): ReactElement {
    const {applicationName} = useBranding();
    const {id, name, principal} = useWorkspace();
    const [creating, setCreatorOpen] = useState(false);
    const navigate = useNavigate();

    return (
        <>
            <Menu
                align="start"
                trigger={(
                    <button
                        type="button"
                        className={`flex h-9 min-w-0 items-center gap-2 rounded-sm text-left hover:bg-rail-lift ${compact ? "w-8 justify-center" : "w-full px-1.5"}`}
                    >
                        <BrandMark size={20} />
                        <span className={compact ? "sr-only" : "min-w-0 flex-1"}>
                            <span className="block truncate leading-4 font-semibold">{name}</span>
                            <span className="block truncate text-tiny leading-3.5 text-rail-mute">{applicationName}</span>
                        </span>
                        {!compact && <Icon name="down" size={12} className="text-rail-mute" />}
                        <span className="sr-only">Switch workspace</span>
                    </button>
                )}
            >
                <Heading>Workspaces</Heading>
                {principal.workspaces.map(workspace => (
                    <Item
                        key={workspace.workspaceId}
                        checked={workspace.workspaceId === id}
                        onSelect={() => void navigate({
                            to: "/$workspace",
                            params: {workspace: workspace.slug},
                            search: {},
                        })}
                    >
                        {workspace.name}
                    </Item>
                ))}
                {principal.user?.administrator === true && (
                    <>
                        <Divider />
                        <Item icon="add" onSelect={() => setCreatorOpen(true)}>New workspace</Item>
                    </>
                )}
            </Menu>
            {creating && <WorkspaceDialog onClose={() => setCreatorOpen(false)} />}
        </>
    );
}
