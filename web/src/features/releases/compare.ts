import type {Schema} from "@/api/client";

type ManifestFile = Schema<"ManifestFile">;
type VariableSource = Schema<"VariableSource">;

/** What a release contains, or what the current configuration would contain if it were released. */
export interface Contents {
    readonly digest: string;
    readonly files: readonly ManifestFile[];
    readonly variables: ReadonlyMap<string, VariableSource>;
    readonly workload: unknown;
}

export interface Comparison {
    readonly identical: boolean;
    readonly added: readonly string[];
    readonly changed: readonly string[];
    readonly removed: readonly string[];
    readonly variables: readonly string[];
    readonly workload: boolean;
}

export function readManifest(digest: string, {files, variables, workload}: Schema<"Manifest">): Contents {
    return {
        digest,
        files,
        variables: new Map(variables.map(({name, literal, secret}) => [name, {
            ...(literal === undefined ? {} : {literal}),
            ...(secret === undefined ? {} : {secret}),
        }])),
        workload,
    };
}

export function readEffective({digest, files, variables, workload}: Schema<"Effective">): Contents {
    return {digest, files, variables: new Map(variables.map(({name, source}) => [name, source])), workload};
}

/** Serialises with sorted keys, because two servers' encodings of one object may order them differently. */
function encodeStable(value: unknown): string {
    return JSON.stringify(value, (_, item: unknown) => {
        if (typeof item !== "object" || item === null || Array.isArray(item)) {
            return item;
        }

        return Object.fromEntries(Object.entries(item).toSorted(([left], [right]) => left < right ? -1 : 1));
    }) ?? "";
}

function sameFile(left: ManifestFile, right: ManifestFile): boolean {
    return left.digest === right.digest
        && (left.template ?? false) === (right.template ?? false)
        && (left.executable ?? false) === (right.executable ?? false);
}

function sameSource(left: VariableSource | undefined, right: VariableSource | undefined): boolean {
    if (left === undefined || right === undefined || left.literal !== right.literal) {
        return false;
    }

    if (left.secret?.id !== right.secret?.id) {
        return false;
    }

    // An unpinned reference takes its version when the release is created, so it cannot be compared yet.
    return left.secret?.version === undefined
        || right.secret?.version === undefined
        || left.secret.version === right.secret.version;
}

export function compareContents(before: Contents, after: Contents): Comparison {
    const older = new Map(before.files.map(file => [file.path, file]));
    const newer = new Map(after.files.map(file => [file.path, file]));
    const names = new Set([...before.variables.keys(), ...after.variables.keys()]);

    return {
        identical: before.digest === after.digest,
        added: [...newer.keys()].filter(path => !older.has(path)),
        changed: [...newer].flatMap(([path, file]) => {
            const previous: ManifestFile | undefined = older.get(path);

            return previous === undefined || sameFile(previous, file) ? [] : [path];
        }),
        removed: [...older.keys()].filter(path => !newer.has(path)),
        variables: [...names]
            .filter(name => !sameSource(before.variables.get(name), after.variables.get(name)))
            .toSorted(),
        workload: encodeStable(before.workload) !== encodeStable(after.workload),
    };
}
