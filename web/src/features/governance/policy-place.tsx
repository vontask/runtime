import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";

type Held = Pick<Schema<"Policy">, "scopeId" | "environmentId" | "instanceId" | "path">;

/** Names where a policy is held, and opens the policies there. */
export function PolicyPlace({policy}: {readonly policy: Held}): ReactElement {
    const {slug, name, findScope, findEnvironment} = useWorkspace();
    const {scopeId, environmentId, instanceId, path} = policy;
    const node = findScope(scopeId);
    const environment = findEnvironment(environmentId);

    return (
        <span className="break-words">
            {node === undefined
                ? <span>a place you cannot see</span>
                : (
                    <Link
                        to="/$workspace/scopes/$scopeId/$view"
                        params={{workspace: slug, scopeId, view: "policies"}}
                        search={previous => ({env: environment?.slug ?? previous.env})}
                        className="inline-block min-h-6 font-medium text-ink decoration-edge underline-offset-3 hover:underline"
                    >
                        {describePath(node, name)}
                    </Link>
                )}
            {environmentId !== undefined && <span>, {environment?.name ?? "one environment"} only</span>}
            {instanceId !== undefined && <span>, one instance</span>}
            {path !== undefined && <span>, <code className="font-mono text-code">{path}</code></span>}
        </span>
    );
}
