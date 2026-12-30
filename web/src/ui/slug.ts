/** Proposes a slug the API accepts: lowercase letters, digits, and single hyphens between them. */
export function createSlug(name: string): string {
    return name
        .normalize("NFKD")
        .replace(/\p{M}/gu, "")
        .toLowerCase()
        .replace(/[^a-z0-9]+/g, "-")
        .slice(0, 63)
        .replace(/^-|-$/g, "");
}
