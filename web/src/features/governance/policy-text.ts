import type {ApiError, Schema} from "@/api/client";

type Settings = Schema<"PolicySettings">;

interface KindText {
    readonly label: string;
    /** Completes "Needed before". */
    readonly detail: string;
    readonly carrier: string;
}

export const POLICY_KINDS: Readonly<Record<Schema<"PolicyKind">, KindText>> = {
    publication: {
        label: "Publishing",
        detail: "a configuration change becomes a revision",
        carrier: "publish it",
    },
    deployment: {
        label: "Deploying",
        detail: "a release is rolled out",
        carrier: "start it",
    },
    administration: {
        label: "Administration",
        detail: "a policy, a grant, a membership, a scope's position, or a retention limit changes",
        carrier: "apply it",
    },
};

export const KIND_ORDER: readonly Schema<"PolicyKind">[] = ["publication", "deployment", "administration"];

export function countApprovals(quantity: number): string {
    if (quantity === 0) {
        return "No approval";
    }

    return quantity === 1 ? "1 approval" : `${quantity} approvals`;
}

/** Australian formatting leaves out the final comma, which the editorial standard asks for. */
export function joinNames(names: readonly string[], type: Intl.ListFormatType = "conjunction"): string {
    return new Intl.ListFormat("en-US", {type}).format(names);
}

export type PersonNames = ReadonlyMap<string, string>;

/** Names people where the reader can see them, and counts the rest. */
export function nameReviewers(reviewers: readonly string[] | undefined, names: PersonNames): string {
    if (reviewers === undefined || reviewers.length === 0) {
        return "anyone who may review here";
    }

    const known: readonly string[] = reviewers.flatMap(id => names.get(id) ?? []);
    const hidden: number = reviewers.length - known.length;

    if (known.length === 0) {
        return hidden === 1 ? "one named person" : `${hidden} named people`;
    }

    const parts: readonly string[] = hidden === 0
        ? known
        : [...known, hidden === 1 ? "one other person" : `${hidden} other people`];

    return joinNames(parts, "disjunction");
}

type Rules = Pick<Settings, "separateAuthors" | "separatePublisher">;

/** The conditions beyond the number of approvals, each as a sentence. */
export function listConditions(
    {separateAuthors, separatePublisher}: Rules,
    kind: Schema<"PolicyKind">,
): readonly string[] {
    return [
        ...(separateAuthors ? ["Approvals by authors do not count."] : []),
        ...(separatePublisher ? [`Whoever approves cannot also ${POLICY_KINDS[kind].carrier}.`] : []),
    ];
}

export function describeSettings(settings: Settings, kind: Schema<"PolicyKind">, names: PersonNames): string {
    const {approvals, reviewers} = settings;

    if (approvals === 0) {
        return "No approval needed.";
    }

    return [
        `${countApprovals(approvals)} from ${nameReviewers(reviewers, names)}.`,
        ...listConditions(settings, kind),
    ].join(" ");
}

/** The requirements that a refused action listed. */
export function readRequirements({details}: ApiError): readonly Schema<"Requirement">[] {
    const listed: unknown = details["requirements"];

    return Array.isArray(listed) ? listed as readonly Schema<"Requirement">[] : [];
}
