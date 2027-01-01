import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

interface Standing {
    readonly tone: StatusTone;
    readonly label: string;
}

export const OUTCOMES: Readonly<Record<Schema<"ChangeHookOutcome">["state"], Standing>> = {
    succeeded: {tone: "settled", label: "Succeeded"},
    failed: {tone: "failed", label: "Failed"},
    interrupted: {tone: "warning", label: "Interrupted"},
    skipped: {tone: "idle", label: "Skipped"},
    deferred: {tone: "waiting", label: "Deferred"},
};

export const REASONS: Readonly<Record<Schema<"PendingHook">["reason"], Standing>> = {
    deferred: {tone: "waiting", label: "Deferred"},
    failed: {tone: "failed", label: "Failed"},
    interrupted: {tone: "warning", label: "Interrupted"},
};

export const MODES: Readonly<Record<Schema<"ChangeHookMode">, string>> = {
    skip: "Skip them",
    automatic: "Run them automatically",
    deferred: "Defer them until someone runs them",
};

export interface HookChoice {
    readonly select: Schema<"HookSelection">["select"];
    readonly names: string;
}

export const PENDING_CHOICE: HookChoice = {select: "pending", names: ""};

/** What to send, or nothing while hooks are to be named and none is. */
export function readSelection({select, names}: HookChoice): Schema<"HookSelection"> | undefined {
    if (select !== "named") {
        return {select};
    }

    const listed: string[] = names.split(/[\s,]+/).filter(name => name !== "");

    return listed.length === 0 ? undefined : {select, names: listed};
}
