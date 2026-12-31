import type {Schema} from "@/api/client";

type Readiness = Schema<"ApprovalReadiness">;
type Requirement = Schema<"Requirement">;
type Decision = Schema<"Decision">;

/** What an approval covers. It counts only while both digests still match. */
export type Digests = Pick<Schema<"ApprovalCreate">, "content" | "impact">;

export function readDigests({content, impact}: Readiness): Digests | undefined {
    return content === undefined || impact === undefined ? undefined : {content, impact};
}

export function matchDigests(left: Partial<Digests> | undefined, right: Partial<Digests> | undefined): boolean {
    return left?.content !== undefined && left.content === right?.content && left.impact === right.impact;
}

/** A token acts for its owner, so both are one person. */
export function identifyPerson({id, ownerId}: Pick<Schema<"Principal">, "id" | "ownerId">): string {
    return ownerId ?? id;
}

/** People whose approval covers what would happen now. Whether each one counts is for the server to say. */
export function listApprovers(decisions: readonly Decision[], readiness: Readiness): ReadonlySet<string> {
    return new Set(decisions
        .filter(decision => decision.action === "approved" && matchDigests(decision, readiness))
        .map(decision => decision.personId));
}

export type Lapse = "content" | "impact";

/** Finds approvals given to an earlier state. Someone who approved again afterwards is not missing. */
export function findLapses(decisions: readonly Decision[], readiness: Readiness): ReadonlyMap<string, Lapse> {
    const lapses = new Map<string, Lapse>();

    if (readDigests(readiness) === undefined) {
        return lapses;
    }

    for (const decision of decisions) {
        if (decision.action === "approved" && !matchDigests(decision, readiness)) {
            lapses.set(decision.id, decision.content === readiness.content ? "impact" : "content");
        }
    }

    return lapses;
}

export function listDemands({requirements}: Readiness): readonly Requirement[] {
    return requirements.filter(({approvals, met}) => approvals > 0 || !met);
}

export function listUnmet({requirements}: Readiness): readonly Requirement[] {
    return requirements.filter(({met}) => !met);
}

export type Barrier =
    | {readonly kind: "permission"}
    | {readonly kind: "author"}
    | {readonly kind: "reviewers"}
    | {readonly kind: "approved"}
    | {readonly kind: "unneeded"}
    | {readonly kind: "blocked"};

interface Reader {
    readonly person: string;
    /** People known to have written the change. The server may know more. */
    readonly authors: ReadonlySet<string>;
    /** Whether the reader holds `proposal.review` at every place concerned. */
    readonly permitted: boolean;
}

/**
 * Explains why the reader's approval would not help. Undefined means that it may, and the server decides. It names a
 * barrier only when every requirement that asks for approvals has it.
 */
export function findBarrier(
    readiness: Readiness,
    decisions: readonly Decision[],
    {person, authors, permitted}: Reader,
): Barrier | undefined {
    const demands: readonly Requirement[] = readiness.requirements.filter(({approvals}) => approvals > 0);

    if (!permitted) {
        return {kind: "permission"};
    }

    if (readDigests(readiness) === undefined) {
        return {kind: "blocked"};
    }

    if (listApprovers(decisions, readiness).has(person)) {
        return {kind: "approved"};
    }

    if (demands.length === 0) {
        return {kind: "unneeded"};
    }

    const listed: readonly Requirement[] = demands
        .filter(({reviewers}) => reviewers === undefined || reviewers.includes(person));

    if (listed.length === 0) {
        return {kind: "reviewers"};
    }

    return authors.has(person) && listed.every(({separateAuthors}) => separateAuthors)
        ? {kind: "author"}
        : undefined;
}

/** Whether enough people approved, but the reader is one of them and somebody else has to carry it out. */
export function awaitsAnother(readiness: Readiness): boolean {
    const unmet: readonly Requirement[] = listUnmet(readiness);

    return unmet.length > 0 && unmet.every(({approvals, received}) => received >= approvals);
}

/** The digests a reader has seen stay fixed until they accept newer ones. */
export function hasMoved(reviewed: Digests | undefined, readiness: Readiness): boolean {
    const digests: Digests | undefined = readDigests(readiness);

    return reviewed !== undefined && digests !== undefined && !matchDigests(reviewed, digests);
}
