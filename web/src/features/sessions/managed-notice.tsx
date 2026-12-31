import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {buttonClass} from "@/ui/button";

import type {SessionAccess} from "./session-access";
import {SessionNotice} from "./session-notice";

interface LinkProps {
    readonly instance: Schema<"Instance">;
    /** Opens this file's configuration. Without one, the link leads to all of the application's configuration. */
    readonly path?: string | undefined;
}

export function ConfigurationLink({instance, path}: LinkProps): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {applicationId, environmentId} = instance;
    const environment: string | undefined = findEnvironment(environmentId)?.slug;

    return (
        <Link
            to="/$workspace/scopes/$scopeId/$view"
            params={{workspace: slug, scopeId: applicationId, view: "configuration"}}
            search={{
                ...(environment === undefined ? {} : {env: environment}),
                ...(path === undefined ? {} : {item: `file:${path}`}),
            }}
            className={buttonClass("plain", true)}
        >
            Change the configuration
        </Link>
    );
}

interface NoticeProps extends LinkProps {
    readonly access: SessionAccess;
    /** The entry is a folder, or stands for several entries. */
    readonly several?: boolean;
    readonly action?: ReactNode;
}

/** Explains what a live change to a file of the active release leads to, and offers the change that lasts. */
export function ManagedNotice({instance, access, path, several = false, action}: NoticeProps): ReactElement {
    return (
        <SessionNotice
            tone="warning"
            title={several ? "This includes files from the configuration" : "This file comes from the configuration"}
            action={<><ConfigurationLink instance={instance} path={several ? undefined : path} />{action}</>}
        >
            {access.configure
                ? "A change made here affects only this instance. Runtime reports it as an edit on the machine, and "
                    + "the next deployment replaces it. Change the configuration instead if it should last."
                : "Your role does not allow you to change configuration, and that includes changing its files on a "
                    + "machine. Somebody who can edit the configuration can make this change so that it lasts."}
        </SessionNotice>
    );
}
