import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import {usePreference} from "@/app/preference";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Icon, type IconName} from "@/ui/icon";

const LINK = "font-medium underline decoration-edge underline-offset-3 hover:decoration-ink";

interface PointerProps {
    readonly icon: IconName;
    readonly title: ReactNode;
    readonly children: ReactNode;
}

function Pointer({icon, title, children}: PointerProps): ReactElement {
    return (
        <li className="flex items-start gap-2.5">
            <Icon name={icon} className="mt-0.5 shrink-0 text-ink-mute" />
            <p>{title}<span className="block text-ink-soft">{children}</span></p>
        </li>
    );
}

/** Shows somebody new how applications are organised and where the things around them are, until they close it. */
export function WorkspaceGuide({node}: {readonly node: ScopeNode}): ReactElement | null {
    const {slug, name, holds} = useWorkspace();
    const [closed, storeClosed] = usePreference("guide.applications");

    if (closed === "closed") {
        return null;
    }

    return (
        <section aria-label="How applications are organised" className="mb-6 rounded-md border border-rule px-4 py-3">
            <div className="flex items-start justify-between gap-4">
                <p className="max-w-3xl">
                    Open an application for its instances, configuration, and releases. A group holds applications that
                    share settings, and whatever you configure for {name} applies to all of them.
                </p>
                <Button
                    small
                    tone="quiet"
                    icon="close"
                    aria-label="Close this introduction"
                    onClick={() => storeClosed("closed")}
                />
            </div>
            <ul className="mt-3 grid gap-x-8 gap-y-3 sm:grid-cols-2 lg:grid-cols-4">
                <Pointer
                    icon="file"
                    title={(
                        <Link
                            to="/$workspace/scopes/$scopeId/$view"
                            params={{workspace: slug, scopeId: node.scope.id, view: "configuration"}}
                            search={previous => ({env: previous.env})}
                            className={LINK}
                        >
                            Shared configuration
                        </Link>
                    )}
                >
                    Files and variables for every application
                </Pointer>
                <Pointer
                    icon="template"
                    title={<Link to="/$workspace/templates" params={{workspace: slug}} className={LINK}>Templates</Link>}
                >
                    Ready-made applications to start from
                </Pointer>
                {holds("secret.read") && (
                    <Pointer
                        icon="secret"
                        title={<Link to="/$workspace/secrets" params={{workspace: slug}} className={LINK}>Secrets</Link>}
                    >
                        Passwords and tokens that files refer to
                    </Pointer>
                )}
                <Pointer
                    icon="instance"
                    title={(
                        <Link to="/$workspace/instances" params={{workspace: slug}} className={LINK}>Instances</Link>
                    )}
                >
                    Everything that runs, across all applications
                </Pointer>
            </ul>
        </section>
    );
}
