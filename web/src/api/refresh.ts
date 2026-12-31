import type {Query, QueryClient} from "@tanstack/react-query";

/** Queries that say whether a draft is still open, and those that the server answers only while it is. */
const STANDINGS: ReadonlySet<string> = new Set(["draft/one", "proposal/one"]);
const CALCULATIONS: ReadonlySet<string> = new Set(["draft/preview", "draft/diff", "draft/readiness"]);

/**
 * Refreshes a workspace's cached queries for the resources that match. Whatever is calculated from an open draft waits
 * until pages know whether it still is, because they stop asking once it has closed.
 */
export async function refreshResources(
    client: QueryClient,
    workspaceId: string,
    matches: (resource: string) => boolean,
): Promise<void> {
    function refresh(selects: (name: string) => boolean): Promise<void> {
        return client.invalidateQueries({
            queryKey: [workspaceId],
            predicate: ({queryKey: [, resource, part]}: Query) => matches(String(resource))
                && selects(`${String(resource)}/${String(part)}`),
        });
    }

    const rest: Promise<void> = refresh(name => !STANDINGS.has(name) && !CALCULATIONS.has(name));

    await refresh(name => STANDINGS.has(name));

    // Pages render new data in a later task than the one that delivers it.
    await new Promise(resolve => setTimeout(resolve));

    await Promise.all([rest, refresh(name => CALCULATIONS.has(name))]);
}
