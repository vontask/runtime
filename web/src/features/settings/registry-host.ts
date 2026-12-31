const HUB = "docker.io";

const ALIASES: ReadonlySet<string> = new Set(["index.docker.io", "registry-1.docker.io"]);

/** Writes a host as the server stores it. */
export function normaliseHost(text: string): string {
    const host: string = text.trim().toLowerCase();

    return ALIASES.has(host) ? HUB : host;
}

/** Says why the server would refuse a host. */
export function checkHost(host: string): string | undefined {
    if (host.includes("/")) {
        return "Enter only the host, without https:// and without the name of an image.";
    }

    const [name = ""] = host.split(":");
    const valid: boolean = /^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$/.test(host);

    // An image reference that starts with a plain word names a repository on Docker Hub, not a host.
    return valid && (host.includes(".") || host.includes(":") || name === "localhost")
        ? undefined
        : "Enter a host such as ghcr.io or registry.example.com:5000.";
}
