import type {Schema} from "@/api/client";

interface AuditText {
    readonly title: string;
    /** The name of what was acted on, when the record carries one. */
    readonly subject: string | undefined;
}

const RESOURCES: Readonly<Record<string, string>> = {
    enrolment: "enrolment token",
    token: "API token",
    grant: "grant",
};

/** Actions whose own words would mislead a reader. */
const PHRASES: Readonly<Record<string, string>> = {
    "session.created": "Signed in",
    "session.deleted": "Signed out",
    "release.rolled_back": "Rolled back to release",
    "instance.commanded": "Sent instance command",
};

const NAMING_KEYS: readonly string[] = ["name", "title", "path", "role", "message"];

function capitalise(text: string): string {
    return text.charAt(0).toUpperCase() + text.slice(1);
}

/**
 * Reads an action such as `grant.created`. The API leaves the set of actions open, so the words come from the action
 * itself instead of a list that would silently miss new ones.
 */
export function describeAudit({action, details = {}}: Pick<Schema<"Audit">, "action" | "details">): AuditText {
    const [resource = action, verb = ""] = action.split(".");
    const words: string = verb.replaceAll("_", " ");

    const naming: unknown = NAMING_KEYS
        .map(key => details[key])
        .find(value => typeof value === "string" && value !== "");

    const version: unknown = details["version"] ?? details["number"];

    const parts: readonly string[] = [
        ...(typeof naming === "string" ? [naming] : []),
        ...(typeof version === "number" ? [`${resource === "revision" ? "r" : "v"}${version}`] : []),
    ];

    return {
        title: PHRASES[action] ?? capitalise(`${words} ${RESOURCES[resource] ?? resource}`.trim()),
        subject: parts.length === 0 ? undefined : parts.join(" "),
    };
}
