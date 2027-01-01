import {ApiError} from "@/api/client";
import {explainCode} from "@/features/transfers/transfer-text";

export interface SessionText {
    readonly title: string;
    readonly detail: string;
}

/** Refusals whose own message does not say enough to somebody looking at a console or at files. */
const TEXTS: Readonly<Record<string, SessionText>> = {
    agent_unreachable: {
        title: "The agent is not connected",
        detail: "Runtime cannot reach the machine at the moment. The application may well be running, because it does "
            + "not depend on this connection.",
    },
    approval_required: {
        title: "A policy requires approval for this",
        detail: "A live change cannot be approved. Change the configuration instead, where the change can be "
            + "reviewed, and then deploy it.",
    },
    channel_elsewhere: {
        title: "This server cannot reach the agent",
        detail: "Another Runtime server holds the agent's connection, and this one does not know its address. An "
            + "administrator of the installation can set RUNTIME_REPLICA_URL for each server.",
    },
    file_exists: {
        title: "Something with this name already exists",
        detail: "Choose another name, or replace the existing file.",
    },
    file_not_found: {
        title: "This is no longer here",
        detail: "It may have been moved or deleted, possibly by the application itself.",
    },
    file_not_text: {
        title: "This file cannot be shown as text",
        detail: "It holds something other than UTF-8 text. You can download it instead.",
    },
    address_forbidden: {
        title: "This address is not on the public internet",
        detail: "Runtime refuses loopback, private, link-local, carrier-grade NAT, multicast, unspecified, and mapped "
            + "addresses, including after a redirect.",
    },
    fetch_failed: {
        title: "The source could not be fetched",
        detail: "It may be unavailable, refused the request, or answer with an error. Nothing was saved.",
    },
    fetch_timeout: {
        title: "The source stopped answering",
        detail: "Its connection or response took too long. Nothing was saved.",
    },
    redirect_limit: {
        title: "The source redirects too often",
        detail: "Runtime follows at most five redirects. Use the final address instead.",
    },
    url_credentials: {
        title: "The address contains a sign-in",
        detail: "Remove the user or password from the URL. Runtime does not send credentials when fetching.",
    },
    url_invalid: {
        title: "This is not a valid address",
        detail: "Enter a complete HTTP or HTTPS URL of at most 4,096 characters.",
    },
    url_scheme: {
        title: "Only HTTP and HTTPS can be fetched",
        detail: "File, data, FTP, and other schemes are refused.",
    },
    file_too_large: {
        title: "This file is too large",
        detail: "Text can be shown and edited up to 1 MiB, and larger files can be uploaded and downloaded. Copies are "
            + "limited to the operator's archive size and entry limits.",
    },
    filter_invalid: {
        title: "The search filters are not valid",
        detail: "Name at least one filter and use valid size and time bounds.",
    },
    mode_invalid: {
        title: "This mode is not valid",
        detail: "The mode must be three octal digits from 000 to 777.",
    },
    path_linked: {
        title: "This path contains a link",
        detail: "Runtime does not follow links. Choose a path that holds ordinary files and folders.",
    },
    path_special: {
        title: "This path is a special file",
        detail: "Links, pipes, sockets, and devices cannot be read, copied, or changed here.",
    },
    outcome_unknown: {
        title: "Nobody knows how this ended",
        detail: "The agent stopped or lost its record at a moment when the change may have taken effect. Check the "
            + "files before you repeat it.",
    },
    not_started: {
        title: "This never started",
        detail: "The request did not reach the agent, so nothing was changed. You can try again.",
    },
    file_job_expired: {
        title: "This took longer than a day",
        detail: "Runtime ends such jobs after 24 hours.",
    },
    file_job_limit: {
        title: "Too many jobs are waiting",
        detail: "One instance can have 20 unfinished jobs on its files. Wait until some have ended, or cancel one.",
    },
    file_job_finished: {
        title: "This has already ended",
        detail: "It was too late to cancel. Refresh the folder to see the result.",
    },
    job_cancelled: {
        title: "Somebody cancelled this",
        detail: "It ended before it was complete.",
    },
    forbidden: {
        title: "You no longer have access",
        detail: "Your role does not allow this for the application in this environment. A workspace administrator can "
            + "grant it.",
    },
    instance_busy: {
        title: "The instance is busy",
        detail: "A deployment or another change is using its files. Nothing was changed, so you can try again in a "
            + "moment.",
    },
    instance_moving: {
        title: "The instance is moving",
        detail: "Its files are being synchronized with another machine, so this change was refused. Try again after "
            + "the move has finished or been cancelled.",
    },
    instance_importing: {
        title: "Data is being imported",
        detail: "The instance is receiving data from its machine, so this change was refused. Try again after the "
            + "import has finished or been cancelled.",
    },
    instance_stopped: {
        title: "The application is not running",
        detail: "It can receive commands again once it has started.",
    },
    instance_unplaced: {
        title: "The instance has no machine yet",
        detail: "It is still waiting for an agent that can run it.",
    },
    not_deployed: {
        title: "Nothing has been deployed here yet",
        detail: "The first deployment creates the instance's files.",
    },
    not_found: {
        title: "This instance no longer exists",
        detail: "It was removed, or your access to it has ended.",
    },
    path_managed: {
        title: "The active release owns this file",
        detail: "Changing it here affects only this instance, until the next deployment.",
    },
    path_protected: {
        title: "This path is protected",
        detail: "A template or a policy protects it from people who may not reveal secrets where the rule is set. An "
            + "administrator of that place can change the rule.",
    },
    rate_limited: {
        title: "Too many requests",
        detail: "Wait a minute, and then try again.",
    },
    secret_protected: {
        title: "This file may contain secrets",
        detail: "Runtime wrote variables into it, and your role does not allow you to reveal secret values.",
    },
    session_ended: {
        title: "The session has ended",
        detail: "Sessions end after 12 hours, or when the instance moves to another machine.",
    },
    session_limit: {
        title: "Too many sessions are open",
        detail: "One person can have 16 consoles and file requests open at once, and so can everybody who uses one "
            + "instance together. Close a console in another tab, and then try again.",
    },
    session_lost: {
        title: "The connection to the agent was lost",
        detail: "If you were making a change, check whether it took effect before you repeat it.",
    },
    transfer_ended: {
        title: "The transfer has already ended",
        detail: "It finished or failed, or somebody cancelled it. The Transfers page shows which.",
    },
    transfer_limit: {
        title: "Too many transfers are under way",
        detail: "Wait until some of them have finished, or cancel one on the Transfers page.",
    },
    transfer_placing: {
        title: "The file is already being put in place",
        detail: "It is too late to cancel. Refresh the folder to see it.",
    },
    transfer_stalled: {
        title: "Nothing has moved for a while",
        detail: "The machine keeps what it has received, so trying again continues from there.",
    },
    unauthenticated: {
        title: "You are signed out",
        detail: "Sign in again in another tab, and then continue here.",
    },
    unreachable: {
        title: "The Runtime server is not answering",
        detail: "Running applications are not affected by this.",
    },
    unsupported: {
        title: "The provider does not support this",
        detail: "The instance runs through a provider that offers no access of this kind.",
    },
};

/** Titles for refusals of the control plane, whose own messages say the rest. */
const REFUSALS: Readonly<Record<string, string>> = {
    agent_unsupported: "The agent is too old",
    invalid_request: "The request is not valid",
};

export function explainSession(error: unknown): SessionText {
    if (!(error instanceof ApiError)) {
        return {title: "The request failed", detail: error instanceof Error ? error.message : "The reason is unknown."};
    }

    const {code, message} = error;

    return TEXTS[code] ?? {title: REFUSALS[code] ?? "The agent refused this", detail: explainCode(code) ?? message};
}
