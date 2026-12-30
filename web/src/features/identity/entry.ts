/**
 * The address to return to after signing in. Only a path on this origin is accepted, because the value arrives in a
 * link that anyone can write.
 */
export function readDestination(next: string | undefined): string {
    if (next === undefined) {
        return "/";
    }

    try {
        const address = new URL(next, location.origin);

        return address.origin === location.origin && next.startsWith("/") ? address.pathname + address.search : "/";
    } catch {
        return "/";
    }
}
