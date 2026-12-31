import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {useFormer} from "@/features/scopes/former";

interface LinkProps {
    readonly scopeId: string;
    /** Opens the scope in this environment instead of the one being viewed. */
    readonly environmentId?: string;
}

/** Names a scope with its parent, because leaf names such as "web" repeat across a large tree. */
export function ScopeLink({scopeId, environmentId}: LinkProps): ReactElement {
    const {slug, name, findScope, findEnvironment} = useWorkspace();
    const node = findScope(scopeId);
    const former = useFormer(node === undefined).get(scopeId);
    const parent = node?.parent;

    if (node === undefined && former !== undefined) {
        return (
            <span title={former.path}>
                {former.name}
                <span className="text-ink-mute"> ({former.deletedAt === undefined ? "archived" : "deleted"})</span>
            </span>
        );
    }

    if (node === undefined) {
        return <span className="text-ink-mute">Removed or not visible</span>;
    }

    return (
        <Link
            to="/$workspace/scopes/$scopeId/$view"
            params={{workspace: slug, scopeId, view: "state"}}
            search={previous => ({env: findEnvironment(environmentId)?.slug ?? previous.env})}
            className="decoration-edge underline-offset-3 hover:underline"
        >
            {parent !== undefined && parent.depth > 0 && (
                <span className="text-ink-mute">{parent.scope.name} / </span>
            )}
            <span className="font-medium">{node.scope.kind === "root" ? name : node.scope.name}</span>
        </Link>
    );
}
