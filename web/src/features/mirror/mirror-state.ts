import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

type Mirror = Schema<"Mirror">;
type Recovery = Schema<"MirrorRecovery">;

export interface Address {
    readonly kind: "https" | "ssh";
    /** Host and port, which is what stored host keys belong to. */
    readonly host: string;
}

/** Reads the address forms that the server accepts. Undefined for anything else. */
export function parseAddress(text: string): Address | undefined {
    const url: string = text.trim();

    if (url.startsWith("https://") || url.startsWith("ssh://")) {
        const kind: Address["kind"] = url.startsWith("ssh:") ? "ssh" : "https";
        const authority: string = url.slice(url.indexOf("//") + 2).split("/", 1)[0] ?? "";
        const server: string = authority.slice(authority.lastIndexOf("@") + 1).toLowerCase();

        if (server === "" || /\s/.test(server)) {
            return undefined;
        }

        // A colon inside brackets belongs to an IPv6 address and not to a port.
        const ported: boolean = /:\d+$/.test(server);

        return {kind, host: ported ? server : `${server}:${kind === "ssh" ? "22" : "443"}`};
    }

    const scp: string | undefined = /^[^/@\s]+@([^/:\s]+):.+$/.exec(url)?.[1];

    return scp === undefined ? undefined : {kind: "ssh", host: `${scp.toLowerCase()}:22`};
}

/** Whether the stored credential may stay for another address. A token never follows an address. */
export function keepsCredential(mirror: Mirror, url: string): boolean {
    if (mirror.credential === undefined || url.trim() === mirror.url) {
        return mirror.credential !== undefined;
    }

    return mirror.credential.kind === "ssh_key" && parseAddress(url)?.kind === "ssh";
}

/** Whether host keys have to be scanned before the address can be saved. */
export function needsKeys(mirror: Mirror | undefined, url: string): boolean {
    const next: Address | undefined = parseAddress(url);

    if (next?.kind !== "ssh") {
        return false;
    }

    return mirror === undefined || mirror.hostKeys.length === 0 || parseAddress(mirror.url)?.host !== next.host;
}

/** Another address or branch is copied from the first revision again. */
export function restartsHistory(mirror: Mirror, url: string, branch: string): boolean {
    return url.trim() !== mirror.url || branch.trim() !== mirror.branch;
}

export function stateTone(state: Mirror["state"]): StatusTone {
    switch (state) {
        case "current":
            return "settled";
        case "pending":
            return "moving";
        case "failing":
            return "failed";
        case "diverged":
        case "credential_required":
            return "warning";
        case "disabled":
            return "idle";
    }
}

export function stateLabel(state: Mirror["state"]): string {
    switch (state) {
        case "current":
            return "Up to date";
        case "pending":
            return "Copying";
        case "failing":
            return "Failing";
        case "diverged":
            return "Diverged";
        case "credential_required":
            return "Credential required";
        case "disabled":
            return "Disabled";
    }
}

const CODES: Readonly<Record<string, string>> = {
    address_forbidden: "Runtime is not permitted to connect to this address.",
    unreachable: "The host could not be reached.",
    timed_out: "The host did not answer in time.",
    tls_failed: "The certificate of the host could not be verified.",
    redirected: "The host redirected the request. Use the final address of the repository.",
    host_key_mismatch: "The host identified itself with a key that is not stored with the mirror.",
    access_denied: "The host refused the credential, or the credential may not write.",
    repository_missing: "The host knows no such repository, or hides it from this credential.",
    push_refused: "The host refused the commits. Check branch protection and size limits.",
    protocol_failed: "The answer of the host could not be understood.",
    credential_required: "The mirror has no credential for its address. Enter one.",
    credential_unreadable: "The stored credential cannot be decrypted. Enter it again.",
};

export function explainCode(code: string, message?: string): string {
    return CODES[code] ?? message ?? "The attempt failed.";
}

export function explainDivergence(code: Schema<"MirrorDivergenceCode">): string {
    switch (code) {
        case "foreign_commits":
            return "Somebody else added commits to the branch.";
        case "history_rewritten":
            return "The history of the branch was rewritten, so the expected commit is no longer part of it.";
        case "revision_ahead":
            return "The repository has revisions that this database lacks, as happens after restoring a backup. "
                + "Look at the repository before you accept, because the numbers of those revisions "
                + "will be used again.";
        case "other_workspace":
            return "The branch mirrors another workspace.";
        case "foreign_repository":
            return "The branch holds something that is not a mirror.";
    }
}

export function stepLabel(name: Schema<"MirrorTestStep">["name"]): string {
    switch (name) {
        case "connect":
            return "Connect";
        case "host_key":
            return "Verify the host";
        case "sign_in":
            return "Sign in";
        case "read":
            return "Read";
        case "write":
            return "Write";
        case "history":
            return "Check the branch";
    }
}

export function recoveryTone(state: Recovery["state"]): StatusTone {
    switch (state) {
        case "queued":
        case "running":
            return "moving";
        case "waiting":
            return "warning";
        case "succeeded":
            return "settled";
        case "failed":
            return "failed";
        case "cancelled":
            return "idle";
    }
}

export interface Actions {
    readonly execute: boolean;
    readonly resume: boolean;
    readonly cancel: boolean;
}

/** What a recovery in this state still allows. */
export function recoveryActions({state, dryRun}: Pick<Recovery, "state" | "dryRun">): Actions {
    return {
        execute: dryRun && state === "succeeded",
        resume: state === "waiting" || state === "failed",
        cancel: state !== "succeeded" && state !== "cancelled",
    };
}
