import type {Schema} from "@/api/client";

/** A record of a workspace, which always has a scope, or of the installation, which never does. */
export type AuditRecord = Schema<"InstallationAudit"> & Partial<Schema<"Audit">>;

interface AuditText {
    readonly title: string;
    /** The name of what was acted on, when the record carries one. */
    readonly subject: string | undefined;
}

const RESOURCES: Readonly<Record<string, string>> = {
    enrolment: "enrolment token",
    token: "API token",
    grant: "grant",
    destination: "audit destination",
    master_key: "master key",
    discovered_file: "unmanaged file",
    loop_change: "live change",
    import_profile: "import profile",
};

/** Actions whose own words would mislead a reader. */
const PHRASES: Readonly<Record<string, string>> = {
    "session.created": "Signed in",
    "session.deleted": "Signed out",
    "account.reset_issued": "Issued a reset code for an account",
    "account.recovered": "Reset an account",
    "second_factor.prepared": "Started adding a second factor",
    "release.rolled_back": "Rolled back to release",
    "instance.commanded": "Sent instance command",
    "instance.data_erased": "Deleted the data of a removed instance",
    "registry.stored": "Stored access to an image registry",
    "registry.deleted": "Deleted access to an image registry",
    "console.history_read": "Read earlier console output",
    "console.command_sent": "Sent a console command",
    "file.listed": "Listed files",
    "file.change_requested": "Asked to change a file",
    "file.folder_created": "Created a folder",
    "file.written": "Saved a file",
    "loop.decided": "Decided about a live change",
    "loop.credential_decided": "Decided about a credential in a live change",
    "loop.credential_refused": "Could not carry out a decision about a credential",
    "loop.suspended": "Suspended Loop",
    "loop.released": "Ended a suspension of Loop",
    "loop_change.observed": "Detected a live change",
    "loop_change.pending": "Prepared a live change",
    "loop_change.held": "Put a live change on hold",
    "loop_change.conflict": "Found a live change in conflict",
    "loop_change.suppressed": "Slowed down a file that changes too often",
    "loop_change.superseded": "Replaced a live change with a newer one",
    "discovered_file.read": "Read an unmanaged file",
    "inventory.requested": "Asked for a search for unmanaged files",
    "file.copied": "Copied a file or folder",
    "file.mode_changed": "Changed a file mode",
    "file.searched": "Searched files",
    "governance.overridden": "Overrode approval requirements",
    "deployment.held": "Held deployment for approval",
    "target.live_blocked": "Could not apply published configuration",
    "operation.contradicted": "Found that an agent finished an operation that Runtime had ended",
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

    const parts: readonly string[] = [
        ...(typeof naming === "string" ? [naming] : []),
        ...(typeof version === "number" ? [`${resource === "revision" ? "r" : "v"}${version}`] : []),
    ];

    const plan: string | undefined = details["dryRun"] === true ? PLANS[action] : undefined;
    const title: string = plan ?? PHRASES[action] ?? capitalise(`${words} ${RESOURCES[resource] ?? resource}`.trim());
    const reason: string | undefined = findReason(action, code);

    return {
        title: reason === undefined ? title : `${title}: ${reason}`,
        subject: parts.length === 0 ? undefined : parts.join(" "),
    };
}

function findReason(action: string, code: string | undefined): string | undefined {
    return action.startsWith("mirror") && code !== undefined ? MIRROR_REASONS[code] : undefined;
}

/** Says what went differently from an ordinary success. Undefined when nothing did. */
export function describeOutcome({action, outcome, code, occurrences}: AuditRecord): string | undefined {
    const repeats: string = occurrences > 1 ? `, ${occurrences} times` : "";

    if (outcome === "succeeded") {
        return occurrences > 1 ? `${occurrences} times` : undefined;
    }

    const verb: string = outcome === "denied" ? "Refused" : "Failed";

    // A code that the title already puts into words would only repeat it.
    const raw: string = code === undefined || findReason(action, code) !== undefined ? "" : ` (${code})`;

    return `${verb}${raw}${repeats}`;
}
