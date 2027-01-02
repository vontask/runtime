import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

export type LiveChange = Schema<"LoopChange">;
export type LiveState = Schema<"LoopState">;
export type LoopTarget = Schema<"LoopTarget">;

interface StateText {
    readonly label: string;
    readonly tone: StatusTone;
    /** Explains the state where the server gives no reason. */
    readonly detail: string;
}

export const STATES: Readonly<Record<LiveState, StateText>> = {
    observed: {
        label: "Recorded",
        tone: "idle",
        detail: "The policy records this change and asks for nothing else.",
    },
    pending: {
        label: "Collecting edits",
        tone: "moving",
        detail: "Runtime waits a moment for other edits to the application, so that they can be handled together.",
    },
    held: {
        label: "On hold",
        tone: "warning",
        detail: "Runtime cannot use this edit yet. It checks again when something relevant changes.",
    },
    conflict: {
        label: "Conflict",
        tone: "failed",
        detail: "Two sides changed the same place, so a person has to choose one.",
    },
    proposed: {
        label: "In a change request",
        tone: "waiting",
        detail: "The edit is part of an open change request and follows its outcome.",
    },
    published: {
        label: "Published",
        tone: "settled",
        detail: "The change is part of the published configuration.",
    },
    restored: {
        label: "Restored",
        tone: "settled",
        detail: "The edited file was backed up and the published content put back.",
    },
    rejected: {
        label: "Rejected",
        tone: "idle",
        detail: "The change was turned down and is not part of the configuration.",
    },
    kept: {
        label: "Kept on the instance",
        tone: "idle",
        detail: "Somebody chose to leave the running file as it is, without publishing it.",
    },
    withheld: {
        label: "Content not sent",
        tone: "warning",
        detail: "The file changed, but its content stayed on the machine.",
    },
    suppressed: {
        label: "Changing too often",
        tone: "warning",
        detail: "The file keeps changing, so Runtime waits until it has been quiet.",
    },
    superseded: {
        label: "Out of date",
        tone: "idle",
        detail: "Newer content took its place, or the file matches the configuration again.",
    },
};

/** Why a change is in its state. The API leaves the set of codes open, so an unknown one falls back to the message. */
const REASONS: Readonly<Record<string, string>> = {
    settling: "The file has to stay the same for a moment before its content is used.",
    mandatory_configuration: "A group above fixes this part of the configuration, so the application cannot change it.",
    validation_failed: "The configuration would no longer be valid with this change.",
    destructive: "The change removes more than half of the file, so somebody has to confirm it.",
    missing_file: "A configured file is gone. Runtime never publishes a deletion by itself.",
    instances_diverge: "Instances of the application hold different content for this file.",
    source_changed: "The configuration changed the same place since the release was made.",
    churn: "The file changed so often that Runtime now checks it less frequently.",
    slowed: "The file changes often, so only its latest content is used, at longer intervals.",
    oscillation: "The file keeps returning to earlier content, as if two programs were writing to it.",
    credential: "The change holds what looks like a credential, so the value stayed on the machine.",
    partly_withheld: "Some keys hold credentials and stayed on the machine. The other keys are used without them.",
    newer_content: "The file changed again, so the newer content took its place.",
    overridden: "A setting of the application itself hides this part, so the change would have no effect.",
    secret_changed: "A value that comes from a secret was changed on the machine.",
    secret_present: "The content holds the value of a secret.",
    binary: "The file is not text.",
    too_large: "The file is too large to compare as text.",
    asset: "The file is stored as an asset, and the policy does not include assets.",
    upload_pending: "The file is still being uploaded to asset storage and checked there.",
    asset_too_large: "The file is larger than this installation allows for an asset.",
    credentials_detected: "The uploaded file holds credentials, which somebody has to allow in the asset first.",
    invalid_change: "The change cannot be combined with the present configuration.",
    malformed: "The file cannot be read in its own format, so its keys cannot be compared.",
    unsupported_document: "The change cannot be expressed as changed keys, for example because of a YAML anchor.",
    state_invalid: "The agent on the machine has to rebuild its record of this instance first.",
    restart_required: "The new content takes effect with the next ordinary deployment.",
    policy_changed: "The policy changed, so the file is compared again.",
    suspended: "Live changes are paused for this application and environment.",
    approval_required: "A publication policy asks for approval.",
    proposal_rejected: "The change request with this edit was rejected.",
    restore_requested: "Somebody asked for the published content. The file is replaced when the machine next reports.",
    instance_moved: "The instance moved to another machine, whose files are compared instead.",
    settled: "The running file matches the configuration again.",
    escalated: "The change reached the limit of its policy.",
    reconciliation_failed: "The edit could not be processed. Runtime tries again.",
    secret_shared: "The secret behind this value is used elsewhere too, so a person has to choose what happens to it.",
};

export function explainReason(reason: string | undefined, message?: string): string | undefined {
    return REASONS[reason ?? ""] ?? message;
}

export function explainState({state, reason, message}: Pick<LiveChange, "state" | "reason" | "message">): string {
    return explainReason(reason, message) ?? STATES[state].detail;
}

/** Reasons that go away by themselves, so that nobody has to act on them. */
const PASSING: ReadonlySet<string> = new Set([
    "settling",
    "churn",
    "slowed",
    "upload_pending",
    "state_invalid",
    "restart_required",
    "policy_changed",
    "restore_requested",
    "reconciliation_failed",
]);

/** Keeps the warning for what a person has to decide. */
export function assessState({state, reason = ""}: Pick<LiveChange, "state" | "reason">): StatusTone {
    const {tone} = STATES[state];

    return tone === "warning" && PASSING.has(reason) ? "waiting" : tone;
}

/** What the change consists of, which a list shows without the content itself. */
const FORMS: Readonly<Record<Schema<"LoopForm">, string>> = {
    patch: "Some keys changed",
    content: "Text changed",
    asset: "New version of a binary",
    missing: "File is missing",
    withheld: "Content not sent",
};

/** A binary consists of a file in asset storage, including one that replaces another under a new name. */
export function isBinary({form, successor}: Pick<LiveChange, "form" | "successor">): boolean {
    return form === "asset" || successor !== undefined;
}

export function describeForm({form, successor}: Pick<LiveChange, "form" | "successor">): string {
    return successor === undefined ? FORMS[form] : `Replaced by ${successor.path.split("/").at(-1) ?? successor.path}`;
}

export const MODES: Readonly<Record<Schema<"LoopMode">, {readonly label: string; readonly detail: string}>> = {
    observe: {
        label: "Record only",
        detail: "Records every change for people to look at. Nothing is published or replaced.",
    },
    proposal: {
        label: "Ask for approval",
        detail: "Opens a change request with the edits, and somebody decides whether they are published.",
    },
    direct: {
        label: "Publish automatically",
        detail: "Publishes edits at once. Where a policy asks for approval, a change request is opened instead.",
    },
    authoritative: {
        label: "Undo automatically",
        detail: "Records the edit, then replaces the running file with the published content.",
    },
    disabled: {
        label: "Off",
        detail: "Edits to configured files are not detected at all.",
    },
};

export const DRIFTS: Readonly<Record<Schema<"LoopDrift">, {readonly label: string; readonly detail: string}>> = {
    tolerate: {
        label: "Leave it",
        detail: "The file stays as it is until the change has been decided.",
    },
    restore: {
        label: "Put the published content back",
        detail: "The file is backed up and replaced. The edit is still recorded and can still be published.",
    },
    escalate: {
        label: "Leave it and raise an alert",
        detail: "The file stays as it is, and an alert appears on the overview and is sent to webhooks.",
    },
};

/** States that somebody has to decide about, most of which would otherwise stay as they are. */
export const DECISION_STATES: readonly LiveState[] = ["conflict", "held", "withheld", "suppressed"];

export type ChangeView = "decide" | "moving" | "recorded" | "settled" | "all";

interface ViewText {
    readonly label: string;
    /** Undefined lists every state. */
    readonly states: readonly LiveState[] | undefined;
    readonly empty: string;
}

export const CHANGE_VIEWS: Readonly<Record<ChangeView, ViewText>> = {
    decide: {label: "Needs a decision", states: DECISION_STATES, empty: "No edit is waiting for a decision."},
    moving: {
        label: "In progress",
        states: ["pending", "proposed"],
        empty: "No edit is on its way into the configuration.",
    },
    recorded: {label: "Recorded only", states: ["observed"], empty: "No edit has only been recorded."},
    settled: {
        label: "Decided",
        states: ["published", "restored", "rejected", "kept", "superseded"],
        empty: "No edit has been decided.",
    },
    all: {label: "All", states: undefined, empty: "No running file differs from the configuration."},
};

export function readView(text: string | undefined): ChangeView {
    return text !== undefined && Object.hasOwn(CHANGE_VIEWS, text) ? text as ChangeView : "decide";
}

/** Problems of a whole application and environment that its agents report. */
const DIAGNOSTICS: Readonly<Record<string, string>> = {
    state_invalid: "The machine is rebuilding its record of this instance and restores nothing until then.",
};

export function explainDiagnostic({code, message}: Schema<"LoopDiagnostic">): string {
    return DIAGNOSTICS[code] ?? message;
}

/** What a list of events calls something that is not a state of a change. */
const TARGET_EVENTS: Readonly<Record<string, StateText>> = {
    suspended: {label: "Live changes paused", tone: "failed", detail: "Runtime stopped to protect the configuration."},
    released: {label: "Live changes resumed", tone: "settled", detail: "Edits are handled again."},
    alarmed: {label: "Alert raised", tone: "warning", detail: "A person has to look at this."},
    recovered: {label: "Alert resolved", tone: "settled", detail: "The problem no longer exists."},
};

export function describeEvent({state, reason, message}: Schema<"LoopEvent">): StateText {
    const text: StateText = Object.hasOwn(STATES, state)
        ? STATES[state as LiveState]
        : TARGET_EVENTS[state] ?? {label: state, tone: "idle", detail: ""};

    return {...text, detail: message ?? explainReason(reason) ?? text.detail};
}
