import type {ApiError, Schema} from "@/api/client";
import {countNoun} from "@/features/groups/group-text";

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
        detail: "a policy, someone's access, a membership, the place of an application, or a retention limit changes",
        carrier: "apply it",
    },
    loop: {
        label: "Live changes",
        detail: "a file changes on a running instance",
        carrier: "publish it",
    },
    detection: {
        label: "Detection",
        detail: "a credential is recognised",
        carrier: "store it",
    },
    protected: {
        label: "Protected path",
        detail: "a live file or folder is accessed",
        carrier: "access it",
    },
};

/** The kinds that ask for approval. The others hold settings of their own instead. */
export const APPROVAL_KINDS: readonly Schema<"PolicyKind">[] = ["publication", "deployment", "administration"];

export const KIND_ORDER: readonly Schema<"PolicyKind">[] = [...APPROVAL_KINDS, "loop", "detection", "protected"];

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

const LOOP_MODES: Readonly<Record<Schema<"LoopMode">, string>> = {
    direct: "Publishes live changes.",
    proposal: "Opens a change request for live changes.",
    observe: "Records live changes.",
    authoritative: "Records live changes and restores the published content.",
    disabled: "Ignores live changes.",
};

const NONCOMPLIANCE: Readonly<Record<Exclude<Schema<"LoopResponse">, "continue">, string>> = {
    escalate: "Raises an alert",
    quarantine: "Quarantines the instance",
    shutdown: "Stops the instance",
};

function describeDrift({mode, drift, toleranceMinutes, followUp}: Schema<"LoopSettings">): string | undefined {
    if (mode === "authoritative" || mode === "disabled") {
        return undefined;
    }

    if (drift === "restore") {
        return "Restores the published content until they are approved.";
    }

    if (drift === "escalate") {
        return "Leaves them running and raises an alert.";
    }

    return toleranceMinutes === undefined
        ? "Leaves them running."
        : `Leaves them running for ${countNoun(toleranceMinutes, "minute")}, then `
            + (followUp === "restore" ? "restores the published content." : "raises an alert.");
}

/** What decides about a live change, each as a sentence. */
export function describeLoop(settings: Schema<"LoopSettings">): string {
    const {mode, destination, apply, representation, credentials, assets} = settings;
    const {freshnessHours, noncompliance, discovery} = settings;
    const rules: readonly Schema<"LoopDiscoveryRule">[] = discovery?.rules ?? [];

    return [
        LOOP_MODES[mode ?? "observe"],
        describeDrift(settings),
        destination === "application" && "Publishes for every environment of the application.",
        apply === "live" && "Applies published changes to running instances.",
        representation === "file" && "Replaces whole files instead of changed keys.",
        credentials === "adopt" && "Turns credentials into secrets.",
        assets === true && "Includes changed binaries.",
        freshnessHours !== undefined
            && `Machines may use it for ${countNoun(freshnessHours, "hour")} without confirmation.`,
        noncompliance !== undefined && noncompliance.action !== "continue"
            && `${NONCOMPLIANCE[noncompliance.action]} after ${countNoun(noncompliance.afterMinutes ?? 0, "minute")} `
                + "of noncompliance.",
        rules.some(({exclude}) => exclude !== true) && "Lists files outside the configuration.",
        rules.some(({adopt}) => adopt === true) && "Imports new files without a person.",
    ].filter(Boolean).join(" ");
}

export function describeDetection({rules = [], intake}: Schema<"DetectionSettings">): string {
    const secret: number = rules.filter(({treatment}) => treatment === "secret").length;
    const ordinary: number = rules.length - secret;

    return [
        secret > 0 && `${countNoun(secret, "rule")} for credentials.`,
        ordinary > 0 && `${countNoun(ordinary, "exception")}.`,
        intake === "protect" && "Refuses content with credentials until somebody decides.",
        intake === "warn" && "Only warns about credentials in new content.",
    ].filter(Boolean).join(" ");
}

export function describeSettings(settings: Settings, kind: Schema<"PolicyKind">, names: PersonNames): string {
    if (kind === "protected") {
        return "Requires permission to reveal secrets where this policy is held.";
    }

    const {approvals, reviewers, loop, detection} = settings;

    if (loop !== undefined) {
        return describeLoop(loop);
    }

    if (detection !== undefined) {
        return describeDetection(detection);
    }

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
