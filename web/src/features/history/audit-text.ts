import type {Schema} from "@/api/client";

/** A record of a workspace, which always has a scope, or of the installation, which never does. */
export type AuditRecord = Schema<"InstallationAudit"> & Partial<Schema<"Audit">>;

interface AuditText {
    readonly title: string;
    /** The name of what was acted on, when the record carries one. */
    readonly subject: string | undefined;
    /** The version or target that follows the name. */
    readonly detail: string | undefined;
}

const RESOURCES: Readonly<Record<string, string>> = {
    enrolment: "enrolment token",
    token: "API token",
    grant: "access",
    scope: "application or group",
    destination: "audit destination",
    master_key: "master key",
    discovered_file: "file outside the configuration",
    loop_change: "live change",
    import_profile: "import profile",
};

/** Actions whose own words would mislead a reader. */
const PHRASES: Readonly<Record<string, string>> = {
    "session.created": "Signed in",
    "session.deleted": "Signed out",
    "account.reset_issued": "Issued a reset code for an account",
    "account.recovered": "Reset an account",
    "password.imported": "Imported a password for an account",
    "password.converted": "Replaced an imported password hash at sign-in",
    "second_factor.prepared": "Started adding a second factor",
    "grant.created": "Gave access with the role",
    "grant.updated": "Changed access with the role",
    "grant.deleted": "Removed access with the role",
    "member.created": "Added a member",
    "member.deleted": "Removed a member",
    "release.rolled_back": "Rolled back to release",
    "instance.commanded": "Sent instance command",
    "instance.data_erased": "Deleted the data of a removed instance",
    "registry.stored": "Stored access to an image registry",
    "registry.deleted": "Deleted access to an image registry",
    "console.history_read": "Read earlier console output",
    "console.command_sent": "Sent a console command",
    "file.listed": "Listed files",
    "file.change_requested": "Asked to change a file",
    "file.cancel_requested": "Asked to cancel a file job",
    "file.folder_created": "Created a folder",
    "file.written": "Saved a file",
    "loop.decided": "Decided about a live change",
    "loop.credential_decided": "Decided about a credential in a live change",
    "loop.credential_refused": "Could not carry out a decision about a credential",
    "loop.suspended": "Paused live changes",
    "loop.released": "Resumed live changes",
    "loop_change.observed": "Detected a live change",
    "loop_change.pending": "Prepared a live change",
    "loop_change.held": "Put a live change on hold",
    "loop_change.conflict": "Found a live change in conflict",
    "loop_change.suppressed": "Slowed down a file that changes too often",
    "loop_change.superseded": "Replaced a live change with a newer one",
    "discovered_file.read": "Read a file outside the configuration",
    "inventory.requested": "Asked for a search for files outside the configuration",
    "file.copied": "Copied a file or folder",
    "file.mode_changed": "Changed a file mode",
    "file.searched": "Searched files",
    "governance.overridden": "Overrode approval requirements",
    "deployment.held": "Held deployment for approval",
    "target.live_blocked": "Could not apply published configuration",
    "operation.contradicted": "Found that a machine finished an operation that Runtime had ended",
    "retention.updated": "Changed how long audit records are kept",
    "content_retention.updated": "Changed which releases and revisions keep their assets",
    "audit.exported": "Exported audit records",
    "audit.pruned": "Removed old audit records",
    "audit.record_missing": "Found audit records missing",
    "audit.verification_failed": "Found the audit log altered",
    "audit.restarted": "Continued a broken audit log",
    "storage.checked": "Tested the storage profiles",
    "storage.accepted": "Accepted a new location of a storage profile",
    "destination.failed": "Could not deliver audit records",
    "destination.recovered": "Delivered audit records again",
    "mirror.created": "Set up the mirror",
    "mirror.updated": "Changed the mirror",
    "mirror.deleted": "Deleted the mirror",
    "mirror.tested": "Tested the mirror",
    "mirror.host_scanned": "Scanned the keys of the mirror's host",
    "mirror.sync_requested": "Asked the mirror to copy now",
    "mirror.divergence_accepted": "Accepted the mirror's other commits",
    "mirror.diverged": "Mirror stopped",
    "mirror.failed": "Could not copy to the mirror",
    "mirror.recovered": "Copied to the mirror again",
    "mirror_recovery.created": "Started a recovery from the mirror",
    "mirror_recovery.executed": "Carried out a recovery plan from the mirror",
    "mirror_recovery.resumed": "Resumed a recovery from the mirror",
    "mirror_recovery.cancelled": "Cancelled a recovery from the mirror",
    "mirror_recovery.completed": "Completed a recovery from the mirror",
    "mirror_recovery.failed": "Could not recover from the mirror",
    "recovery.settings_changed": "Changed the settings for backups of Runtime",
    "recovery.requested": "Started a backup of Runtime",
    "recovery.finished": "Finished a backup of Runtime",
    "recovery.reported": "Reported a backup of Runtime by another tool",
    "recovery.overdue": "Found that a backup of Runtime is overdue",
    "recovery.restored": "Restored Runtime from a backup",
    "update.checked": "Checked for releases of Runtime",
    "update.previewed": "Previewed an update of Runtime",
    "update.settings_changed": "Changed the update settings",
    "update.started": "Started an update of Runtime",
    "update.paused": "Paused an update of Runtime",
    "update.resumed": "Resumed an update of Runtime",
    "update.cancelled": "Cancelled an update of Runtime",
    "update.finished": "Finished an update of Runtime",
    "agent.update_finished": "Finished updating the agent on a machine",
};

/** The end of an update reads by how it ended, which only the details of its record say. */
const ENDINGS: Readonly<Record<string, Readonly<Record<string, string>>>> = {
    "update.finished": {
        succeeded: "Updated Runtime",
        failed: "Could not update Runtime",
        cancelled: "Ended a cancelled update of Runtime",
    },
    "agent.update_finished": {
        succeeded: "Updated the agent on a machine",
        restored: "Could not update the agent on a machine, so its previous version was restored",
        failed: "Could not update the agent on a machine",
        skipped: "Skipped the update of the agent on a machine",
        cancelled: "Cancelled the update of the agent on a machine",
    },
};

/** Why an update was refused or went wrong, which follows the title in place of the code. */
const UPDATE_REASONS: Readonly<Record<string, string>> = {
    update_failed: "the new version is not in place",
    update_active: "another update had not ended",
    update_blocked: "something blocks the update",
    update_plan_changed: "the outcome had changed since the preview",
    update_settings_changed: "somebody else changed the settings first",
    update_ended: "the update had already ended",
    update_source_unavailable: "the releases could not be read",
    idempotency_mismatch: "the request repeated the key of another one",
    release_refused: "the release could not be verified or does not fit",
    downgrade_unsupported: "an older version is never installed",
    source_too_old: "an intermediate version is needed first",
    artifact_missing: "the release has nothing for this system",
    staging_failed: "the new version gave no usable answer",
    drain_timeout: "operations were still running",
    snapshot_failed: "the database could not be copied",
    database_unreachable: "the database could not be reached",
    migration_failed: "a migration failed",
    start_failed: "the new version did not start",
    unhealthy: "the new version was not healthy",
    interrupted: "the updater stopped before the new version was confirmed",
};

/** A plan changes nothing, so it must not read like a recovery that did. */
const PLANS: Readonly<Record<string, string>> = {
    "mirror_recovery.created": "Asked for a plan of a recovery from the mirror",
    "mirror_recovery.completed": "Planned a recovery from the mirror",
};

/** Why the mirror or a recovery from it went wrong, which follows the title in place of the code. */
const MIRROR_REASONS: Readonly<Record<string, string>> = {
    address_forbidden: "Runtime may not connect to that address",
    unreachable: "the host could not be reached",
    timed_out: "the host did not answer in time",
    tls_failed: "the host's certificate could not be verified",
    redirected: "the host redirected to another address",
    host_key_mismatch: "the host presented an unknown key",
    access_denied: "access was denied",
    repository_missing: "the repository was not found",
    push_refused: "the host refused the commits",
    protocol_failed: "the host's answer could not be understood",
    credential_required: "a credential is needed",
    credential_unreadable: "the stored credential cannot be decrypted",
    commit_missing: "the commit was not found",
    repository_too_large: "the repository is too large",
    internal_error: "an unexpected error occurred",
    foreign_commits: "the branch has commits that Runtime did not make",
    history_rewritten: "the history of the branch was rewritten",
    revision_ahead: "the repository has revisions that Runtime lacks",
    other_workspace: "the branch mirrors another workspace",
    foreign_repository: "the branch holds something other than a mirror",
    format_unsupported: "the commit uses an unknown format",
    mirror_invalid: "the commit is not a valid mirror",
    workspace_not_empty: "the workspace is no longer empty",
    forbidden: "the permissions it needs are missing",
    mirror_changed: "the mirror has another address now",
    content_withheld: "the repository does not hold the content",
    archived: "the item was archived",
    datastore_required: "a datastore has to be registered",
    dependency_missing: "something it needs is missing",
};

/** Common codes whose own words would not explain them. Others read well enough without their underscores. */
const REASONS: Readonly<Record<string, string>> = {
    forbidden: "missing permission",
    unauthenticated: "not signed in",
    invalid_credentials: "wrong name or password",
    internal: "unexpected error",
    internal_error: "unexpected error",
    not_found: "it no longer exists",
    validation_failed: "invalid input",
    version_conflict: "somebody else changed it first",
    quota_exceeded: "a quota is used up",
};

const NAMING_KEYS: readonly string[] = ["name", "title", "path", "role", "message"];

function capitalise(text: string): string {
    return text.charAt(0).toUpperCase() + text.slice(1);
}

/**
 * Reads an action such as `grant.created`. The API leaves the set of actions open, so the words come from the action
 * itself instead of a list that would silently miss new ones.
 */
export function describeAudit(
    {action, code, details = {}}: Pick<AuditRecord, "action" | "code" | "details">,
): AuditText {
    const [resource = action, verb = ""] = action.split(".");
    const words: string = verb.replaceAll("_", " ");

    const naming: unknown = NAMING_KEYS
        .map(key => details[key])
        .find(value => typeof value === "string" && value !== "");

    const version: unknown = details["version"] ?? details["number"];

    const target: unknown = details["to"];

    const parts: readonly string[] = [
        ...(typeof version === "number" ? [`${resource === "revision" ? "r" : "v"}${version}`] : []),
        ...(isUpdate(action) && typeof target === "string" ? [target] : []),
    ];

    const plan: string | undefined = details["dryRun"] === true ? PLANS[action] : undefined;
    const ending: string | undefined = ENDINGS[action]?.[String(details["state"])];

    const title: string = plan ?? ending ?? PHRASES[action]
        ?? capitalise(`${words} ${RESOURCES[resource] ?? resource}`.trim());

    // The end of a run keeps its code in the details, because the record itself succeeded.
    const recorded: unknown = code ?? details["code"];
    const reason: string | undefined = findReason(action, typeof recorded === "string" ? recorded : undefined);

    return {
        title: reason === undefined ? title : `${title}: ${reason}`,
        subject: typeof naming === "string" ? naming : undefined,
        detail: parts.length === 0 ? undefined : parts.join(" "),
    };
}

function findReason(action: string, code: string | undefined): string | undefined {
    if (code === undefined) {
        return undefined;
    }

    if (isUpdate(action)) {
        return UPDATE_REASONS[code];
    }

    return action.startsWith("mirror") ? MIRROR_REASONS[code] : undefined;
}

function isUpdate(action: string): boolean {
    return action.startsWith("update.") || action === "agent.update_finished";
}

/** Says what went differently from an ordinary success. Undefined when nothing did. */
export function describeOutcome({action, outcome, code, occurrences}: AuditRecord): string | undefined {
    const repeats: string = occurrences > 1 ? `, ${occurrences} times` : "";

    if (outcome === "succeeded") {
        return occurrences > 1 ? `${occurrences} times` : undefined;
    }

    const verb: string = outcome === "denied" ? "Refused" : "Failed";

    // A code that the title already puts into words would only repeat it.
    const hidden: boolean = code === "failed" || findReason(action, code) !== undefined;

    const reason: string = code === undefined || hidden
        ? ""
        : `: ${REASONS[code] ?? code.replaceAll("_", " ")}`;

    return `${verb}${reason}${repeats}`;
}
