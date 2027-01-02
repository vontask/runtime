import {listApplications, traceLineage, type Permission, type Place, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import type {StatusTone} from "@/ui/status";

export type FoundFile = Schema<"DiscoveredFile">;
export type FoundState = Schema<"DiscoveredState">;
type AdoptionState = Schema<"DiscoveredAdoptionState">;

type Permit = (permission: Permission, place: Place) => boolean;

interface StateText {
    readonly label: string;
    readonly tone: StatusTone;
}

export const FILE_STATES: Readonly<Record<FoundState, StateText>> = {
    candidate: {label: "Not in the configuration", tone: "waiting"},
    imported: {label: "Imported", tone: "moving"},
    dismissed: {label: "Dismissed", tone: "idle"},
    managed: {label: "Managed", tone: "settled"},
    gone: {label: "Gone", tone: "idle"},
};

interface ViewText {
    readonly label: string;
    readonly states: readonly FoundState[];
    /** Keeps files only whose automatic adoption has one of these states. */
    readonly adoption?: readonly AdoptionState[];
    readonly empty: string;
}

export type FileView = "candidate" | "held" | "imported" | "dismissed" | "all";

export const FILE_VIEWS: Readonly<Record<FileView, ViewText>> = {
    candidate: {
        label: "Undecided",
        states: ["candidate"],
        empty: "No file outside the configuration is waiting for a decision.",
    },
    held: {
        label: "Held back",
        states: ["candidate"],
        adoption: ["held", "rejected"],
        empty: "No file that a policy imports automatically is held back here.",
    },
    imported: {
        label: "Imported",
        states: ["imported", "managed"],
        empty: "No discovered file has been imported here.",
    },
    dismissed: {label: "Dismissed", states: ["dismissed"], empty: "No discovered file has been dismissed here."},
    all: {
        label: "All",
        states: ["candidate", "imported", "dismissed", "managed", "gone"],
        empty: "Discovery has not found any file here.",
    },
};

export function readFileView(state: string | undefined): FileView {
    return state !== undefined && Object.hasOwn(FILE_VIEWS, state) ? state as FileView : "candidate";
}

/** Why the text of a file stayed on the machine. */
const WITHHELD: Readonly<Record<Schema<"WithheldReason">, string>> = {
    binary: "The file is not text. Importing it first uploads it as an asset.",
    too_large: "The file is too large to collect as text. Importing it first uploads it as an asset.",
    credentials: "The file seems to consist of credentials, so its content never left the machine.",
    log: "Log files are only listed, because they grow with everything that happens.",
    database: "Databases are only listed, because a copy taken while they are in use would be unreliable.",
    world: "Game worlds are only listed as one entry, because the application writes them all the time.",
    session: "Session data is only listed, because it belongs to a running process or to a person.",
    off: "The policy lists this file without collecting its content.",
};

/** Kinds of files that an import refuses no matter who asks. */
const BARRED: ReadonlySet<string> = new Set(["credentials", "log", "database", "session", "world"]);

export function explainWithheld({withheld, content}: Pick<FoundFile, "withheld" | "content">): string | undefined {
    if (withheld !== undefined) {
        return WITHHELD[withheld];
    }

    return content ? undefined : "The collected content has expired. Search again to collect it anew.";
}

const UPLOADS: Readonly<Record<Schema<"DiscoveredUpload">["state"], string>> = {
    wanted: "The machine uploads the file as an asset. It can be imported afterwards.",
    stored: "The file has been uploaded as an asset and can be imported now.",
    failed: "The upload as an asset failed. Importing the file requests it again.",
};

/** Why a file has to wait, or what stands in the way of its content. */
export function explainFile(file: Pick<FoundFile, "withheld" | "content" | "upload">): string | undefined {
    return file.upload === undefined ? explainWithheld(file) : UPLOADS[file.upload.state];
}

const ADOPTIONS: Readonly<Record<AdoptionState, string>> = {
    waiting: "A policy imports this file automatically.",
    held: "A policy would import this file automatically, but it was held back.",
    proposed: "A policy imported this file automatically, and its change request awaits a review.",
    published: "A policy imported this file automatically.",
    rejected: "The change request with this file was rejected. If its content changes, a new one is opened.",
};

/** What became of an automatic import, for a file that a policy asks for. */
export function explainAdoption({adoption}: Pick<FoundFile, "adoption">): string | undefined {
    if (adoption === undefined) {
        return undefined;
    }

    const {state, message} = adoption;
    const reason: string = message === undefined || state === "rejected" ? "" : ` ${message}`;

    return ADOPTIONS[state] + reason;
}

/** Whether an import has something to take over, either collected text or a digest that names an asset. */
export function isImportable({state, withheld, content, digest, upload}: FoundFile): boolean {
    if (state !== "candidate" || upload?.state === "wanted" || (withheld !== undefined && BARRED.has(withheld))) {
        return false;
    }

    return content || (digest !== undefined && (withheld === "binary" || withheld === "too_large"));
}

export type FileAction = "import" | "dismiss" | "return";

/** What the reader can do with a file, the obvious next step first. */
export function listFileActions(file: FoundFile, can: Permit): readonly FileAction[] {
    const {state, applicationId, environmentId, instanceId} = file;
    const place: Place = {scopeId: applicationId, environmentId};

    if (!can("config.write", place)) {
        return [];
    }

    if (state === "dismissed") {
        return ["return"];
    }

    if (state !== "candidate") {
        return [];
    }

    const readable: boolean = can("config.read", place) && can("file.read", {...place, instanceId});

    return readable && isImportable(file) ? ["import", "dismiss"] : ["dismiss"];
}

/** Reading collected text needs access to the files of the instance and to the configuration of its application. */
export function canPreview({content, applicationId, environmentId, instanceId}: FoundFile, can: Permit): boolean {
    const place: Place = {scopeId: applicationId, environmentId};

    return content && can("config.read", place) && can("file.read", {...place, instanceId});
}

/** The scopes that all given applications share, from the workspace down. */
export function findShared(applications: readonly (ScopeNode | undefined)[]): readonly ScopeNode[] {
    const [first, ...others] = applications;

    if (first === undefined || others.includes(undefined)) {
        return [];
    }

    const lineages = others.map(node => new Set(traceLineage(node).map(({scope}) => scope.id)));

    return traceLineage(first).filter(({scope}) => lineages.every(lineage => lineage.has(scope.id)));
}

/**
 * How many applications beneath a destination would receive the files besides those that hold them. The server leaves
 * out applications that replace the path themselves, so the real number can be lower.
 */
export function countOthers(destination: ScopeNode | undefined, applications: ReadonlySet<string>): number {
    return listApplications(destination).filter(({scope}) => !applications.has(scope.id)).length;
}

/** What kept a search from reporting everything. */
export const LIMITS: Readonly<Record<Schema<"DiscoveryLimit">, string>> = {
    files: "The search stopped at its limit for files, so more can exist.",
    folders: "The search stopped at its limit for folders, so more can exist.",
    depth: "Some folders lie too deep to be searched.",
    time: "The search ran out of time, so more files can exist.",
    bytes: "The search read as much as it may, so more files can exist.",
    unreadable: "A folder could not be opened.",
    content: "Every file is listed, but the text of some was not collected.",
    stored: "Runtime keeps no more files for this instance.",
};
