import type {Schema} from "@/api/client";
import type {AuditFilter} from "@/api/queries";

/** The page that a list of records belongs to. Readers cannot leave it with the filters. */
export type AuditPlace = Pick<AuditFilter, "scopeId" | "groupId" | "instanceId">;

/** What the filter controls hold. An empty text means that the control does not narrow the list. */
export interface Criteria {
    /** Narrows the records that have loaded. The server cannot search for words. */
    readonly text: string;
    readonly outcome: Schema<"AuditOutcome"> | "";
    readonly person: string;
    readonly actor: Schema<"ActorKind"> | "";
    readonly action: string;
    readonly scope: string;
    readonly environment: string;
    readonly resource: string;
    readonly request: string;
    /** Calendar days in the reader's time zone, both included. */
    readonly first: string;
    readonly last: string;
}

export const NO_CRITERIA: Criteria = {
    text: "",
    outcome: "",
    person: "",
    actor: "",
    action: "",
    scope: "",
    environment: "",
    resource: "",
    request: "",
    first: "",
    last: "",
};

/** The name of every filter in the address. */
export const KEYS: Readonly<Record<keyof Criteria, string>> = {
    text: "search",
    outcome: "state",
    person: "person",
    actor: "actor",
    action: "action",
    scope: "scope",
    environment: "environment",
    resource: "resource",
    request: "request",
    first: "from",
    last: "until",
};

const OUTCOMES: readonly string[] = ["succeeded", "denied", "failed"] satisfies Schema<"AuditOutcome">[];

const ACTORS: readonly string[] = [
    "user", "token", "agent", "integration", "plugin", "system", "unknown",
] satisfies Schema<"ActorKind">[];

/** Whether the server would understand a filter that somebody may have typed into the address. */
function acceptValue(name: string, value: string): boolean {
    switch (name) {
        case "outcome":
            return OUTCOMES.includes(value);
        case "actor":
            return ACTORS.includes(value);
        case "first":
        case "last":
            return /^\d{4}-\d{2}-\d{2}$/.test(value);
        default:
            return true;
    }
}

/** Reads the filters from the address. A value that no control offers counts as unset. */
export function readCriteria(address: object): Criteria {
    const values = new Map<string, unknown>(Object.entries(address));

    const entries = Object.entries(KEYS).map(([name, key]) => {
        const value: unknown = values.get(key);

        return [name, typeof value === "string" && acceptValue(name, value) ? value : ""] as const;
    });

    return {...NO_CRITERIA, ...Object.fromEntries(entries)};
}

/** Midnight at the start of a day where the reader is, which a fixed offset would miss when clocks change. */
function startDay(day: string, offset: number): string | undefined {
    const [year = 0, month = 0, date = 0] = day.split("-").map(Number);
    const instant = new Date(year, month - 1, date + offset);

    return day === "" || Number.isNaN(instant.getTime()) ? undefined : instant.toISOString();
}

export function createFilter(criteria: Criteria): AuditFilter {
    const {outcome, person, actor, action, scope, environment, resource, request, first, last} = criteria;

    const filter: Record<Exclude<keyof AuditFilter, keyof AuditPlace>, string | undefined> & {scopeId: string} = {
        outcome,
        principalId: person,
        actorKind: actor,
        action: action.trim(),
        scopeId: scope,
        environmentId: environment,
        resourceId: resource,
        requestId: request,
        from: startDay(first, 0),
        to: startDay(last, 1),
    };

    return Object.fromEntries(Object.entries(filter).filter(([, value]) => value !== undefined && value !== ""));
}

export function countCriteria(criteria: Criteria): number {
    return Object.keys(createFilter(criteria)).length + (criteria.text === "" ? 0 : 1);
}
