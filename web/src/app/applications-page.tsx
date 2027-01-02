import {Navigate} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {useWorkspace} from "./workspace";

/** The start of the application configuration, which is the page of the workspace at the top of the tree. */
export function ApplicationsPage(): ReactElement | null {
    const {slug, tree} = useWorkspace();
    const {root} = tree;

    return root === undefined
        ? null
        : (
            <Navigate
                to="/$workspace/scopes/$scopeId/$view"
                params={{workspace: slug, scopeId: root.scope.id, view: "state"}}
                search={previous => ({env: previous.env})}
                replace
            />
        );
}
