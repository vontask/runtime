import type {Schema} from "@/api/client";

export type Finding = Schema<"CredentialFinding">;
export type Decisions = Schema<"CredentialDecisions">;
export type Action = Schema<"CredentialAction">;

/** The place whose permissions decide what the reader may do about a finding. */
export interface Site {
    readonly scopeId: string;
    readonly environmentId?: string | undefined;
}

/** What the reader has chosen for each finding. An empty text stands for no choice. */
export type Choices = Readonly<Record<string, Action | "">>;

/** Reads the findings that a refusal lists. */
export function readFindings({findings}: Readonly<Record<string, unknown>>): readonly Finding[] {
    return Array.isArray(findings) ? findings as readonly Finding[] : [];
}

/** Suggests the safe choice where it exists. Keeping a value readable is never suggested. */
export function suggestChoices(findings: readonly Finding[], extracts: boolean): Choices {
    return Object.fromEntries(findings.map(({id, extractable}) => [id, extractable && extracts ? "extract" : ""]));
}

export function writeDecisions(choices: Choices): Decisions {
    return {findings: Object.entries(choices).flatMap(([id, action]) => action === "" ? [] : [{id, action}])};
}

/** Adds later decisions to earlier ones about the same request. */
export function mergeDecisions(earlier: Decisions | undefined, later: Decisions): Decisions {
    return {findings: [...earlier?.findings ?? [], ...later.findings ?? []]};
}

/** Names the place of a finding within its file, variable, or workload. */
export function locateFinding({key = [], line}: Finding): string {
    const place: string = key.join(" › ");

    if (line === undefined) {
        return place;
    }

    return place === "" ? `Line ${line}` : `${place}, line ${line}`;
}

const REASONS: Readonly<Record<string, string>> = {
    name: "Its name suggests a credential",
    section: "It is in a section for credentials",
    address: "The address contains a password",
    format: "It has the format of a known credential",
    file: "Files with this name hold credentials",
    random: "It looks like a random key",
    rule: "A detection rule marks it as a credential",
};

export function explainKind(kind: string): string {
    return REASONS[kind] ?? "It looks like a credential";
}
