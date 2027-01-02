import type {FileAddress} from "@/api/queries";

export interface PathParts {
    /** The folder that holds the entry. Empty for the live directory or the volume itself. */
    readonly folder: string;
    readonly name: string;
}

export function splitPath(path: string): PathParts {
    const slash: number = path.lastIndexOf("/");

    return {folder: path.slice(0, Math.max(0, slash)), name: path.slice(slash + 1)};
}

/** Whether one of the paths lies inside a folder, at any depth. */
export function containsPath(folder: string, paths: readonly string[]): boolean {
    return paths.some(path => path.startsWith(`${folder}/`));
}

export function joinPath(folder: string, name: string): string {
    return folder === "" ? name : `${folder}/${name}`;
}

export interface PathCrumb {
    readonly name: string;
    readonly path: string;
}

/** Lists every folder on the way to a path, and the path itself. */
export function listCrumbs(path: string): readonly PathCrumb[] {
    return path === ""
        ? []
        : path.split("/").map((name, index, names) => ({name, path: names.slice(0, index + 1).join("/")}));
}

/** Accepts a folder as people type it, such as `/plugins/`. */
export function cleanFolder(folder: string): string {
    return folder.trim().replace(/^[/\s]+|[/\s]+$/g, "");
}

/** Explains why a name cannot be used. The agent applies the final rules. */
export function checkName(name: string): string | undefined {
    if (name === "." || name === "..") {
        return "This name has a special meaning. Choose another one.";
    }

    return /[/\\]/.test(name) ? "A name cannot contain a slash." : undefined;
}

/** Explains why a remote address cannot be fetched here. The agent and server apply the final address rules. */
export function checkFetchURL(address: string): string | undefined {
    const trimmed: string = address.trim();

    if (trimmed === "") {
        return "Enter a public HTTP or HTTPS address.";
    }

    if (trimmed.length > 4096) {
        return "The address is longer than 4,096 characters.";
    }

    let parsed: URL;

    try {
        parsed = new URL(trimmed);
    } catch {
        return "Enter a complete HTTP or HTTPS address.";
    }

    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
        return "Only HTTP and HTTPS addresses can be fetched.";
    }

    if (parsed.username !== "" || parsed.password !== "") {
        return "The address must not contain a user or password.";
    }

    return undefined;
}

export function formatMode(mode: number): string {
    return mode.toString(8).padStart(3, "0");
}

export function parseMode(text: string): number | undefined {
    const trimmed: string = text.trim();

    return /^[0-7]{3}$/.test(trimmed) ? parseInt(trimmed, 8) : undefined;
}

export function checkArchive(name: string): boolean {
    return /\.(zip|tar\.gz|tgz)$/i.test(name);
}

/** The address of a file's content. The browser downloads it with the reader's own session. */
export function buildAddress(workspaceId: string, instanceId: string, {path, volume}: FileAddress): string {
    const query = new URLSearchParams({path, ...(volume === undefined ? {} : {volume})});

    return `/api/v1/workspaces/${workspaceId}/instances/${instanceId}/files/content?${query}`;
}

interface FileSearch {
    readonly volume?: string;
    readonly path?: string;
    readonly file?: string;
}

/** The part of a page's address that opens a folder, or a file in it. */
export function writeSearch({path, volume}: FileAddress, file?: string): FileSearch {
    return {
        ...(volume === undefined ? {} : {volume}),
        ...(path === "" ? {} : {path}),
        ...(file === undefined ? {} : {file}),
    };
}

/** Names the directory that every path begins in. */
export function nameRoot(volume: string | undefined): string {
    return volume === undefined ? "the instance's own directory" : `the top of the volume ${volume}`;
}
