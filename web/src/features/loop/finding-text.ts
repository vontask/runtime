import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

/** A recognised credential, which never says anything about the value itself. */
export interface Finding {
    readonly kind: string;
    readonly confidence: Schema<"SensitiveFinding">["confidence"];
    /** Absent or empty in text without structure. */
    readonly key?: readonly string[] | undefined;
    readonly reference?: string | undefined;
    readonly line?: number | undefined;
}

/** The strongest evidence. The agent may know kinds that this version of the dashboard does not. */
const EVIDENCE: Readonly<Record<string, string>> = {
    name: "The name of the key suggests a credential.",
    section: "The section around the key suggests a credential.",
    address: "An address contains a password or a token.",
    format: "The value has the format of a known kind of credential.",
    file: "Files with this name usually hold credentials.",
    random: "The value looks random.",
    rule: "A detection policy names this place as a credential.",
};

interface ConfidenceText {
    readonly label: string;
    readonly tone: StatusTone;
}

export const CONFIDENCE: Readonly<Record<Finding["confidence"], ConfidenceText>> = {
    certain: {label: "Certain", tone: "warning"},
    likely: {label: "Likely", tone: "warning"},
    possible: {label: "Possible", tone: "unknown"},
};

export function explainEvidence(kind: string): string {
    return EVIDENCE[kind] ?? "Detection took it for a credential.";
}

/** Where a finding is, in the words of the file it was made in. */
export function describePlace({key = [], line}: Pick<Finding, "key" | "line">): string {
    if (key.length > 0) {
        return key.join(".");
    }

    return line === undefined ? "The whole file" : `Line ${line}`;
}
