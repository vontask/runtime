/** The pages of a scope. The value is the last segment of the address. */
export type ScopeView = "state" | "configuration" | "releases" | "policies";

const VIEWS: readonly string[] = ["state", "configuration", "releases", "policies"] satisfies readonly ScopeView[];

export function isView(value: string | undefined): value is ScopeView {
    return value !== undefined && VIEWS.includes(value);
}
