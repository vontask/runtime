import type {Schema} from "@/api/client";

type WorkflowStep = Schema<"WorkflowStep">;

/** A step with a key of its own, because steps can be moved and two of them can be equal. */
export interface StepDraft {
    readonly key: number;
    readonly step: WorkflowStep;
}

let latest = 0;

export function draftStep(step: WorkflowStep): StepDraft {
    latest++;

    return {key: latest, step};
}

export function createStep(kind: Schema<"WorkflowStepKind">): WorkflowStep {
    switch (kind) {
        case "power":
            return {kind, action: "restart"};
        case "command":
            return {kind, command: ""};
        case "wait":
            return {kind, seconds: 30};
        default:
            return {kind};
    }
}

/** What a step still lacks before it can be saved. */
export function findGap({kind, command = "", releaseId, seconds = 0}: WorkflowStep): string | undefined {
    if (kind === "command" && command.trim() === "") {
        return "enter the command to send.";
    }

    if (kind === "deploy" && releaseId === undefined) {
        return "choose the release to deploy.";
    }

    return kind === "wait" && !(seconds >= 1) ? "enter how long to wait." : undefined;
}
