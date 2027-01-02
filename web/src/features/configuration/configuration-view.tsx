import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {useWorkspace} from "@/app/workspace";
import {FileGuard} from "@/features/files/file-guard";
import {KeepContext, useKeep, type FileKeep} from "@/features/files/file-keep";

import {ConfigurationBrowser} from "./configuration-browser";
import {ConfigurationLoader} from "./configuration-state";
import {nameOwnedItem} from "./item-pane";

/** The configuration of a workspace, group, or application. It fills the height that its container has. */
export function ConfigurationView({node}: {readonly node: ScopeNode}): ReactElement {
    const {environment, name: root} = useWorkspace();
    const {scope} = node;
    const keep: FileKeep = useKeep();
    const subject: string = scope.kind === "root" ? root : scope.name;

    const reach: string = scope.kind === "application"
        ? `instances of ${subject}${environment === undefined ? "" : ` in ${environment.name}`}`
        : `instances of every application in ${subject}`;

    return (
        <KeepContext value={keep}>
            <ConfigurationLoader node={node}>
                {state => (
                    <ConfigurationBrowser
                        {...state}
                        node={node}
                        style="item"
                        note={`Changes go to your draft. Once published, they reach ${reach} at the next deployment.`}
                    />
                )}
            </ConfigurationLoader>
            <FileGuard keep={keep} describe={nameOwnedItem} />
        </KeepContext>
    );
}
