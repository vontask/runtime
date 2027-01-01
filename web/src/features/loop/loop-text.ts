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
        label: "Settling",
        tone: "moving",
        detail: "Loop waits for the other changes of the application before it uses this one.",
    },
    held: {
        label: "On hold",
        tone: "warning",
        detail: "Loop cannot use this change yet. It checks again when something relevant changes.",
    },
    conflict: {
        label: "Conflict",
        tone: "warning",
        detail: "Two sides changed the same place, and Loop never picks a winner by itself.",
    },
    proposed: {
        label: "In a proposal",
        tone: "waiting",
        detail: "The change is part of an open proposal and follows its outcome.",
    },
    published: {
        label: "Published",
        tone: "settled",
        detail: "The change is part of the published configuration.",
    },
    restored: {
        label: "Restored",
        tone: "settled",
        detail: "The agent backed up the file and put the published content back.",
    },
    rejected: {
        label: "Rejected",
        tone: "idle",
        detail: "The change was turned down and is not part of the configuration.",
    },
    kept: {
        label: "Kept",
        tone: "idle",
        detail: "Somebody chose to leave the running file as it is, without publishing it.",
    },
    withheld: {
        label: "Withheld",
        tone: "warning",
        detail: "The file changed, but its content stayed on the machine.",
    },
    suppressed: {
        label: "Changing too often",
        tone: "warning",
        detail: "The file keeps changing, so Loop waits until it has been quiet.",
    },
    superseded: {
        label: "Replaced",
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
    missing_file: "A managed file is gone. Loop never publishes a deletion by itself.",
    instances_diverge: "Instances of the application hold different content for this file.",
    source_changed: "The configuration changed the same place since the release was made.",
    churn: "The file changed so often that Loop slowed it down.",
    slowed: "The file changes often, so Loop uses only its latest content, once in a while.",
    oscillation: "The file keeps returning to earlier content, as if two programs were writing to it.",
    credential: "The change holds what looks like a credential, so the value stayed on the machine.",
    partly_withheld: "Some keys hold credentials and stayed on the machine. The other keys are used without them.",
    newer_content: "The file changed again, so the newer content took its place.",
    overridden: "A setting of the application itself hides this part, so the change would have no effect.",
    secret_changed: "A value that comes from a secret was changed on the machine.",
    secret_present: "The content holds the value of a secret.",
    binary: "The file is not text.",
    too_large: "The file is too large to compare as text.",
    asset: "The file is a managed asset, and the policy does not include assets.",
    upload_pending: "The file is still being uploaded to asset storage and checked there.",
    asset_too_large: "The file is larger than this installation allows for an asset.",
    credentials_detected: "The uploaded file holds credentials, which somebody has to allow in the asset first.",
    invalid_change: "The change cannot be combined with the present configuration.",
    malformed: "The file cannot be read in its own format, so its keys cannot be compared.",
    unsupported_document: "The change cannot be expressed as changed keys, for example because of a YAML anchor.",
    state_invalid: "The agent has to rebuild its record of this instance first.",
    restart_required: "The new content takes effect with the next ordinary deployment.",
    policy_changed: "The policy changed, so the file is compared again.",
    suspended: "Loop is suspended for this application and environment.",
    approval_required: "A publication policy asks for approval.",
    proposal_rejected: "The proposal that held this change was rejected.",
    restore_requested: "Somebody asked for the published content. The agent replaces the file with its next report.",
    instance_moved: "The instance moved to another machine, whose files are compared instead.",
    settled: "The running file matches the configuration again.",
    escalated: "The change reached the limit of its policy.",
    reconciliation_failed: "The change could not be processed. Loop tries again.",
    secret_shared: "The secret behind this value is used elsewhere too, so a person has to choose what happens to it.",
};

export function explainReason(reason: string | undefined, message?: string): string | undefined {
    return REASONS[reason ?? ""] ?? message;
}

export function explainState({state, reason, message}: Pick<LiveChange, "state" | "reason" | "message">): string {
    return explainReason(reason, message) ?? STATES[state].detail;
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
        label: "Observe",
        detail: "Records every change for people to look at. Nothing is published or replaced.",
    },
    proposal: {
        label: "Propose",
        detail: "Opens a proposal with the changes, and somebody decides whether they are published.",
    },
    direct: {
        label: "Publish",
        detail: "Publishes changes at once. Where a publication policy asks for approval, it opens a proposal instead.",
    },
    authoritative: {
        label: "Restore",
        detail: "Records the change, then replaces the running file with the published content.",
    },
    disabled: {
        label: "Off",
        detail: "Changes to managed files are not detected at all.",
    },
};

export const DRIFTS: Readonly<Record<Schema<"LoopDrift">, {readonly label: string; readonly detail: string}>> = {
    tolerate: {
        label: "Leave it",
        detail: "The file stays as it is until the change has been decided.",
    },
    restore: {
        label: "Put the published content back",
        detail: "The agent backs up the file and replaces it. The change is still recorded and can still be published.",
    },
    escalate: {
        label: "Leave it and raise an alert",
        detail: "The file stays as it is, and an attention event reaches the overview and webhooks.",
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
    decide: {label: "Needs a decision", states: DECISION_STATES, empty: "No change needs a decision."},
    moving: {label: "Under way", states: ["pending", "proposed"], empty: "No change is on its way."},
    recorded: {label: "Recorded", states: ["observed"], empty: "No change has only been recorded."},
    settled: {
        label: "Decided",
        states: ["published", "restored", "rejected", "kept", "superseded"],
        empty: "No change has been decided yet.",
    },
    all: {label: "All", states: undefined, empty: "No running file differs from the configuration."},
};

export function readView(text: string | undefined): ChangeView {
    return text !== undefined && Object.hasOwn(CHANGE_VIEWS, text) ? text as ChangeView : "decide";
}

/** Problems of a whole application and environment that its agents report. */
const DIAGNOSTICS: Readonly<Record<string, string>> = {
    state_invalid: "The agent is rebuilding its record of this instance and restores nothing until then.",
};

export function explainDiagnostic({code, message}: Schema<"LoopDiagnostic">): string {
    return DIAGNOSTICS[code] ?? message;
}

/** What a list of events calls something that is not a state of a change. */
const TARGET_EVENTS: Readonly<Record<string, StateText>> = {
    suspended: {label: "Loop suspended", tone: "failed", detail: "Loop stopped to protect the configuration."},
    released: {label: "Suspension ended", tone: "settled", detail: "Loop continued."},
    alarmed: {label: "Attention raised", tone: "warning", detail: "Loop asked for a person."},
    recovered: {label: "Attention resolved", tone: "settled", detail: "The problem no longer exists."},
};

export function describeEvent({state, reason, message}: Schema<"LoopEvent">): StateText {
    const text: StateText = Object.hasOwn(STATES, state)
        ? STATES[state as LiveState]
        : TARGET_EVENTS[state] ?? {label: state, tone: "idle", detail: ""};

    return {...text, detail: message ?? explainReason(reason) ?? text.detail};
}
