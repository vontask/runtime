import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Status} from "@/ui/status";

type Version = Schema<"AssetVersion">;

export function isUsable({available, verification}: Version): boolean {
    return available || verification === "declared";
}

/** Says why a version cannot be used, or not yet. Returns undefined for one that can. */
export function describeState({available, verification}: Version): string | undefined {
    switch (verification) {
        case "declared":
            return "being verified";
        case "failed":
            return "failed verification";
        case "confirmed":
            return available ? undefined : "deleted";
    }
}

/** Shows how far the server has come with the digest of a version. Nothing is shown for one that is confirmed. */
export function AssetState({version}: {readonly version: Version}): ReactElement | null {
    const {verification, verified = 0, size} = version;

    switch (verification) {
        case "declared":
            return <Status tone="moving">Verifying, {Math.floor(verified / size * 100)}%</Status>;
        case "failed":
            return <Status tone="failed">Failed verification</Status>;
        case "confirmed":
            return null;
    }
}

/** Explains why a version offers no download. */
export function explainState({verification, failure}: Version): string {
    if (verification === "declared") {
        return "Available once verified";
    }

    if (verification === "confirmed") {
        return "Deleted because nothing used it";
    }

    return failure === "digest_mismatch"
        ? "Storage received something other than the chosen file. Upload it again."
        : "The content was missing from storage. Upload it again.";
}
