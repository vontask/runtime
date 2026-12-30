import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {WorkspaceDialog} from "@/features/settings/workspace-dialog";
import {Icon} from "@/ui/icon";
import {Divider, Heading, Item, Menu} from "@/ui/menu";

import {useWorkspace} from "./workspace";

export function WorkspaceMenu(): ReactElement {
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
                        className="flex h-9 max-w-full min-w-0 items-center gap-1.5 rounded-sm px-3.5 text-lead font-semibold tracking-[-0.01em] hover:bg-hover"
                    >
                        <span className="truncate">{name}</span>
                        <Icon name="down" className="text-ink-mute" />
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
