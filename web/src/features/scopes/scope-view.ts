import type {Scope} from "@/api/access";

/** The pages of a scope. The value is the last segment of the address. */
export type ScopeView = "state" | "instances" | "monitoring" | "configuration" | "releases" | "loop" | "policies"
    | "activity" | "settings";

const VIEWS: readonly string[] = [
    "state", "instances", "monitoring", "configuration", "releases", "loop", "policies", "activity",
    "settings",
] satisfies readonly ScopeView[];

/** The areas that show the whole workspace, where its own pages for the same subjects used to be. */
const AREAS = {
    instances: "/$workspace/instances",
    monitoring: "/$workspace/monitoring",
    loop: "/$workspace/loop",
    activity: "/$workspace/activity",
} as const;

type AreaPath = (typeof AREAS)[keyof typeof AREAS];

/** The page to show for a scope that may not have the requested one. */
export function pickView(requested: string | undefined, kind: Scope["kind"]): ScopeView {
    const missing: boolean = (requested === "releases" && kind !== "application")
        || (requested === "instances" && kind !== "group")
        || (kind === "root" && findArea(requested) !== undefined);

    return isView(requested) && !missing ? requested : "state";
}

/** Where an old address of the workspace's own page leads now. */
export function findArea(requested: string | undefined): AreaPath | undefined {
    return Object.entries(AREAS).find(([view]) => view === requested)?.[1];
}

/** The tab that a page belongs to. Monitoring opens from the instances, and policies are part of the settings. */
export function pickTab(view: ScopeView, kind: Scope["kind"]): ScopeView {
    switch (view) {
        case "monitoring":
            return kind === "group" ? "instances" : "state";
        case "policies":
            return "settings";
        default:
            return view;
    }
}

export function isView(value: string | undefined): value is ScopeView {
    return value !== undefined && VIEWS.includes(value);
}
