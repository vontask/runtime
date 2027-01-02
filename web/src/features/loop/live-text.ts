import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

export type LiveApplication = Schema<"LiveApplication">;

/** The page on which somebody can take the next step. */
export type LiveStep = "deployment" | "releases" | "configuration" | "policies" | "agents" | "applications";

export interface LiveText {
    readonly label: string;
    readonly tone: StatusTone;
    /** Why the newest revision is not in place. Undefined where it is, or will be shortly. */
    readonly reason?: string;
    /** What a person can do, where anybody has to do something. */
    readonly advice?: string;
    readonly step?: {readonly page: LiveStep; readonly label: string};
}

const DEPLOY = {page: "releases", label: "Open its releases"} as const;

type Obstacle = Pick<LiveText, "reason" | "advice" | "step">;

/** Every known obstacle. An unknown one comes from the deployment gate, which explains itself. */
const OBSTACLES: Readonly<Record<string, Obstacle>> = {
    release_missing: {
        reason: "The application has never been deployed here.",
        advice: "Deploy it once. Later revisions then follow without a restart.",
        step: DEPLOY,
    },
    deployment_running: {
        reason: "Another deployment has not finished.",
        advice: "The newest revision follows as soon as it has.",
    },
    approval_required: {
        reason: "A policy asks for approval before anything is deployed here.",
        advice: "The revision takes effect once the deployment has been approved.",
        step: {page: "deployment", label: "Review the deployment"},
    },
    instance_unavailable: {
        reason: "An instance is not ready to receive the revision.",
        advice: "The revision follows as soon as every instance is ready with the active release.",
    },
    deployment_succeeded: {
        reason: "Somebody deployed another release after this revision was published, and that choice stays in place.",
        advice: "The next change to this application continues from there. Deploy the newest revision to continue now.",
        step: DEPLOY,
    },
    deployment_failed: {
        reason: "The deployment of this revision failed, and it is not tried again by itself.",
        advice: "Publish a correction, or deploy the newest revision again.",
        step: DEPLOY,
    },
    deployment_cancelled: {
        reason: "The deployment of this revision was cancelled or refused.",
        advice: "Publish another change, or deploy the newest revision when it may take effect.",
        step: DEPLOY,
    },
    restart_required: {
        reason: "The revision changes more than files that can be replaced while the application runs.",
        advice: "Deploy it when a restart is acceptable.",
        step: DEPLOY,
    },
    path_manual: {
        reason: "The revision also changes a file that the policy leaves to ordinary deployments.",
        advice: "Deploy the revision, or let the policy cover this file as well.",
        step: DEPLOY,
    },
    loop_suspended: {
        reason: "Live changes are paused for this application and environment.",
        advice: "Resume them once the missing files are explained, or deploy the revision.",
        step: {page: "applications", label: "See what went missing"},
    },
    agent_unsupported: {
        reason: "The agent on a machine is too old to replace files without restarting the application.",
        advice: "Update the agent, or deploy the revision when a restart is acceptable.",
        step: {page: "agents", label: "Open the machines"},
    },
    release_invalid: {
        reason: "The configuration of the newest revision is not valid.",
        advice: "Correct the configuration and publish it.",
        step: {page: "configuration", label: "Open the configuration"},
    },
};

const STATES: Readonly<Record<LiveApplication["state"], Pick<LiveText, "label" | "tone">>> = {
    current: {label: "Newest revision in place", tone: "settled"},
    applying: {label: "Being applied without a restart", tone: "moving"},
    waiting: {label: "Waiting to apply", tone: "waiting"},
    paused: {label: "Paused by a deployment", tone: "idle"},
    blocked: {label: "Needs a deployment", tone: "warning"},
};

/** Turns the outcome of live application into words, with the next step for a person. */
export function describeLive({state, code, message}: LiveApplication): LiveText {
    const known: LiveText = STATES[state];

    if (state === "current" || state === "applying") {
        return known;
    }

    const obstacle: Obstacle | undefined = code === undefined ? undefined : OBSTACLES[code];

    if (obstacle === undefined) {
        return {
            ...known,
            ...(state === "blocked" ? {label: "Refused by a policy"} : {}),
            reason: message ?? "The server gave no reason.",
        };
    }

    // The server names the instance, the refusal of the resolver, or the approvals that are missing.
    const named: boolean = code === "instance_unavailable" || code === "release_invalid";

    return {
        ...known,
        ...(code === "loop_suspended" ? {label: "Paused after files went missing"} : {}),
        ...(code === "release_invalid" ? {label: "Configuration is invalid"} : {}),
        ...(code === "agent_unsupported" ? {label: "Agent is too old"} : {}),
        ...obstacle,
        ...(named && message !== undefined ? {reason: message} : {}),
    };
}
