import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {buttonClass} from "@/ui/button";

import {splitPath, writeSearch} from "./file-path";
import type {SessionAccess} from "./session-access";
import {SessionNotice} from "./session-notice";

/** The value of `show` that opens the configuration in the place of the live files. */
export const CONFIGURATION = "configuration";

interface LinkProps {
    readonly instance: Schema<"Instance">;
    /** Opens this file's configuration. Without one, the link leads to all of the application's configuration. */
    readonly path?: string | undefined;
}

/** Shows the configuration in the place of the live files, which keeps what is open and unsaved there. */
export function ConfigurationLink({instance, path}: LinkProps): ReactElement | null {
    const {slug, can} = useWorkspace();
    const {id: instanceId, applicationId: scopeId, environmentId} = instance;

    if (!can("config.read", {scopeId, environmentId})) {
        return null;
    }

    const {folder, name} = splitPath(path ?? "");

    return (
        <Link
            to="/$workspace/instances/$instanceId/$view"
            params={{workspace: slug, instanceId, view: "files"}}
            search={previous => ({
                ...(previous.env === undefined ? {} : {env: previous.env}),
                show: CONFIGURATION,
                ...(path === undefined ? {} : writeSearch({path: folder}, name)),
            })}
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
