import type {Scope} from "@/api/access";

/** The pages of a scope. The value is the last segment of the address. */
export type ScopeView = "state" | "instances" | "monitoring" | "configuration" | "releases" | "policies";

const VIEWS: readonly string[] = [
    "state", "instances", "monitoring", "configuration", "releases", "policies",
] satisfies readonly ScopeView[];

/** The page to show for a scope that may not have the requested one. */
export function pickView(requested: string | undefined, kind: Scope["kind"]): ScopeView {
    const missing: boolean = (requested === "releases" && kind !== "application")
        || (requested === "instances" && kind !== "group");

    return isView(requested) && !missing ? requested : "state";
}

export function isView(value: string | undefined): value is ScopeView {
    return value !== undefined && VIEWS.includes(value);
}
