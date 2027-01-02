import type {Schema} from "@/api/client";

type Verification = Schema<"TakenVolume">["verification"];

const VERIFICATIONS: Readonly<Record<Verification, string>> = {
    pending: "Waiting for confirmation",
    verified: "Confirmed",
    unverified: "Not confirmed",
    unavailable: "Cannot be confirmed",
};

/** How far the recorded provenance of a taken-over volume has been confirmed. */
export function verificationLabel(state: Verification): string {
    return VERIFICATIONS[state];
}

/** Where a taken-over volume came from, or that its source could not be established. */
export function describeSource(source: Schema<"TakenVolumeSource"> | undefined): string {
    if (source === undefined) {
        return "Source unavailable";
    }

    const name: string = source.instanceName ?? source.instanceId;
    const provider: string = source.provider === undefined ? "" : `, ${source.provider}`;

    return `${name}, placement ${source.placement}${provider}`;
}

/** One line about a volume that a takeover adopted. */
export function describeTakenVolume(item: Schema<"TakenVolume">): string {
    return `${item.volume} from ${item.sourceVolume}: ${describeSource(item.source)}; ${verificationLabel(
        item.verification,
    ).toLowerCase()}`;
}
