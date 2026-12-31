import type {Schema} from "@/api/client";
import type {Condition} from "@/features/fleet/condition";

type Subject = Pick<Schema<"Proposal">, "kind" | "state" | "readiness">;

/** A listing has no readiness, so there an open proposal can only be called open. */
export function assessProposal({kind, state, readiness}: Subject): Condition {
    const publication: boolean = kind === "publication";

    switch (state) {
        case "open":
            break;
        case "published":
            return {tone: "settled", label: publication ? "Published" : "Applied"};
        case "rejected":
            return {tone: "idle", label: "Rejected"};
        case "cancelled":
            return {tone: "idle", label: "Cancelled"};
    }

    if (readiness === undefined) {
        return {tone: "waiting", label: "Open"};
    }

    if (readiness.blockers.length > 0) {
        return {tone: "warning", label: publication ? "Cannot be published" : "Cannot be applied"};
    }

    if (readiness.ready) {
        return {tone: "waiting", label: publication ? "Ready to publish" : "Ready to apply"};
    }

    return {tone: "waiting", label: "Awaiting approval"};
}
