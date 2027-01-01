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
};

const NAMING_KEYS: readonly string[] = ["name", "title", "path", "role", "message"];

function capitalise(text: string): string {
    return text.charAt(0).toUpperCase() + text.slice(1);
}

/**
 * Reads an action such as `grant.created`. The API leaves the set of actions open, so the words come from the action
 * itself instead of a list that would silently miss new ones.
 */
export function describeAudit({action, details = {}}: Pick<AuditRecord, "action" | "details">): AuditText {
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

    return {
        title: PHRASES[action] ?? capitalise(`${words} ${RESOURCES[resource] ?? resource}`.trim()),
        subject: parts.length === 0 ? undefined : parts.join(" "),
    };
}

/** Says what went differently from an ordinary success. Undefined when nothing did. */
export function describeOutcome({outcome, code, occurrences}: AuditRecord): string | undefined {
    const repeats: string = occurrences > 1 ? `, ${occurrences} times` : "";

    if (outcome === "succeeded") {
        return occurrences > 1 ? `${occurrences} times` : undefined;
    }

    const verb: string = outcome === "denied" ? "Refused" : "Failed";

    return `${verb}${code === undefined ? "" : ` (${code})`}${repeats}`;
}
