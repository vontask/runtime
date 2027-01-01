import type {Schema} from "@/api/client";
import {formatBytes} from "@/features/configuration/layers";
import type {StatusTone} from "@/ui/status";

type Transfer = Schema<"Transfer">;
type State = Schema<"TransferState">;

const STATES: Readonly<Record<State, readonly [StatusTone, string]>> = {
    waiting: ["waiting", "Waiting"],
    running: ["moving", "Transferring"],
    paused: ["idle", "Paused"],
    verifying: ["moving", "Verifying"],
    placing: ["moving", "Finishing"],
    succeeded: ["settled", "Completed"],
    failed: ["failed", "Failed"],
    cancelled: ["idle", "Cancelled"],
    expired: ["failed", "Expired"],
};

const REASONS: Readonly<Record<Schema<"TransferReason">, string>> = {
    participant_away: "Waiting for the machine or the client to continue.",
    no_slot: "Waiting for its turn, because the machine is busy with other transfers.",
    insufficient_space: "Waiting for free space on the machine's disk.",
    retrying: "Trying again after an error.",
};

const CODES: Readonly<Record<string, string>> = {
    digest_mismatch: "The content does not match its digest, so it was not used.",
    expired: "Nothing moved for too long, so what had arrived was deleted.",
    file_exists: "A file with this name already exists.",
    file_not_found: "The file no longer exists.",
    forbidden: "Whoever started it no longer has the permission it needs.",
    insufficient_space: "The machine's disk is too full.",
    instance_moved: "The instance has moved to another machine.",
    outcome_unknown: "The machine disappeared while it put the file in place. Check whether the file is there.",
    path_managed: "The active release owns this file.",
    path_protected: "A template or a policy protects this path, which an administrator can change.",
    path_special: "This is a link or a special file, which cannot be transferred.",
    secret_protected: "The file may contain secrets, which your role does not allow you to reveal.",
    source_changed: "The file changed while it was read. Download a snapshot to receive it as it is at one moment.",
    transfer_too_large: "The file exceeds the limit that the operator has set.",
    transfer_unsupported: "The agent on this machine is too old for this. Update it first.",
};

export function describeState({state}: Pick<Transfer, "state">): readonly [StatusTone, string] {
    return STATES[state];
}

/** Explains the code of a transfer that ended without success. Undefined for one that has no text here. */
export function explainCode(code: string): string | undefined {
    return CODES[code];
}

/** Says why nothing moves or why the transfer ended. Undefined when there is nothing to say. */
export function explainTransfer(transfer: Pick<Transfer, "state" | "reason" | "code">): string | undefined {
    const {state, reason, code} = transfer;

    if (state === "failed" || state === "expired") {
        return explainCode(code ?? state) ?? `It ended with the code ${code}.`;
    }

    return state === "waiting" && reason !== undefined ? REASONS[reason] : undefined;
}

const FINAL: ReadonlySet<State> = new Set(["succeeded", "failed", "cancelled", "expired"]);

export function isFinished({state}: Pick<Transfer, "state">): boolean {
    return FINAL.has(state);
}

/** A paused transfer changes only when somebody resumes it. */
export function isMoving(transfer: Pick<Transfer, "state">): boolean {
    return transfer.state !== "paused" && !isFinished(transfer);
}

/** The path of a file, or the name of the archive that a folder arrives as. */
export function nameTransfer({source, target}: Pick<Transfer, "source" | "target">): string {
    const end: Schema<"TransferEnd"> = target.kind === "client" ? source : target;
    const {path = "", archive = false} = end;

    if (!archive) {
        return path;
    }

    return path === "" || path === "." ? "All files, as an archive" : `${path}.tar.gz`;
}

export function formatDuration(seconds: number): string {
    if (seconds < 60) {
        return "less than a minute";
    }

    const minutes: number = Math.ceil(seconds / 60);

    return minutes < 60 ? `${minutes} min` : `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
}

interface Progress {
    readonly done: number;
    /** Undefined for an archive, whose size is known only at its end. */
    readonly size: number | undefined;
    readonly rate: number;
}

/** Describes progress such as `12 MiB of 3.4 GiB, 40 MiB/s, 2 min left`. */
export function describeProgress({done, size, rate}: Progress): string {
    const amount: string = size === undefined ? formatBytes(done) : `${formatBytes(done)} of ${formatBytes(size)}`;

    if (rate < 1) {
        return amount;
    }

    const rest: string = size === undefined ? "" : `, ${formatDuration((size - done) / rate)} left`;

    return `${amount}, ${formatBytes(Math.round(rate))}/s${rest}`;
}
