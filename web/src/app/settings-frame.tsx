import {useParams} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import {SettingsLayout} from "@/ui/settings-layout";

import {findTopic, listSettings} from "./settings-map";
import {useWorkspace, type Workspace} from "./workspace";

interface FrameProps {
    /** The first segment of the address after the workspace. */
    readonly segment: string;
    readonly children: ReactNode;
}

/** Keeps the navigation of the settings beside every page that belongs to them, whatever its address. */
export function SettingsFrame({segment, children}: FrameProps): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {section} = useParams({strict: false});
    const current: string | undefined = findTopic(segment, section)?.key;

    return (
        <SettingsLayout
            label="Settings pages"
            groups={listSettings(workspace).map(({label, topics}) => ({
                label,
                items: topics.map(({key, label: text, note, to}) => ({
                    key,
                    label: text,
                    note,
                    selected: key === current,
                    link: to === undefined
                        ? {to: "/$workspace/settings/$section", params: {workspace: workspace.slug, section: key}}
                        : {to, params: {workspace: workspace.slug}},
                })),
            }))}
        >
            {children}
        </SettingsLayout>
    );
}
