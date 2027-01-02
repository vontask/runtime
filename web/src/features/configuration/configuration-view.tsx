import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {ScopeSwitch} from "@/app/scope-switch";
import {FileGuard} from "@/features/files/file-guard";
import {KeepContext, useKeep, type FileKeep} from "@/features/files/file-keep";

import {ConfigurationBrowser} from "./configuration-browser";
import {ConfigurationLoader} from "./configuration-state";
import {nameOwnedItem} from "./item-pane";

/** The configuration of a workspace, group, or application. It fills the height that its container has. */
export function ConfigurationView({node}: {readonly node: ScopeNode}): ReactElement {
    const {scope} = node;
    const keep: FileKeep = useKeep();

    const reach: string = scope.kind === "application" ? "instances" : "the instances of every application in it";

    return (
        <KeepContext value={keep}>
            <ConfigurationLoader node={node}>
                {state => (
                    <ConfigurationBrowser
                        {...state}
                        node={node}
                        style="item"
                        lead={<ScopeSwitch node={node} />}
                        note={`Edits go to your draft and reach ${reach} with the next deployment.`}
                    />
                )}
            </ConfigurationLoader>
            <FileGuard keep={keep} describe={nameOwnedItem} />
        </KeepContext>
    );
}
