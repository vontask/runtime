const DEPARTURE_KEY = "runtime:departure";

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

/** Remembers where to go once an identity provider sends the browser back to the sign-in page. */
export function storeDeparture(next: string | undefined): void {
    try {
        sessionStorage.setItem(DEPARTURE_KEY, readDestination(next));
    } catch {
        // Without storage the person lands on the start page instead.
    }
}

/** Undefined when this tab is not returning from an identity provider. */
export function readDeparture(): string | undefined {
    try {
        return sessionStorage.getItem(DEPARTURE_KEY) ?? undefined;
    } catch {
        return undefined;
    }
}

export function clearDeparture(): void {
    try {
        sessionStorage.removeItem(DEPARTURE_KEY);
    } catch {
        // Nothing was stored.
    }
}

const ARRIVAL_FAILURES: Readonly<Record<string, string>> = {
    account_not_linked: "No Runtime account is linked to this identity. Ask an administrator to add you.",
    account_link_required: "An account with this email address already exists. Sign in to it with its password, "
        + "then link the provider from your account page.",
    email_unverified: "The identity provider has not verified your email address.",
    provider_refused: "The identity provider did not complete the sign-in.",
    provider_rejected: "Runtime could not trust the identity provider's answer. Try again, and tell an administrator "
        + "if it keeps happening.",
    provider_unavailable: "The identity provider is not answering. You can still sign in with a password.",
    sign_in_expired: "That sign-in took too long or was already used. Start again.",
    fresh_sign_in_required: "Sign in again before you link a provider.",
    identity_linked: "This identity already belongs to another Runtime account.",
    provider_linked: "Your account is already linked to an identity from this provider.",
    rate_limited: "Too many attempts. Wait a few minutes and try again.",
};

/** Explains why signing in through a provider failed. Anyone can write the address, so the text never comes from it. */
export function explainArrival(code: string | undefined): Error | undefined {
    if (code === undefined) {
        return undefined;
    }

    return new Error(ARRIVAL_FAILURES[code] ?? "The sign-in did not finish. Try again.");
}
