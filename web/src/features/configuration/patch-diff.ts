import {formatPath, type Operation} from "./patch-path";

export interface PatchStep {
    readonly key: string;
    readonly path: string;
    readonly before: Operation | undefined;
    readonly after: Operation | undefined;
}

/** Numbers operations on the same path, because a patch may append to one list several times. */
function indexSteps(operations: readonly Operation[]): ReadonlyMap<string, Operation> {
    const steps = new Map<string, Operation>();
    const counts = new Map<string, number>();

    for (const operation of operations) {
        const path: string = formatPath(operation.path);
        const count: number = counts.get(path) ?? 0;

        counts.set(path, count + 1);
        steps.set(JSON.stringify([path, count]), operation);
    }

    return steps;
}

/** Pairs the operations of two patches and leaves out the ones that stay the same. */
export function comparePatches(before: readonly Operation[], after: readonly Operation[]): readonly PatchStep[] {
    const earlier: ReadonlyMap<string, Operation> = indexSteps(before);
    const later: ReadonlyMap<string, Operation> = indexSteps(after);

    return [...new Set([...earlier.keys(), ...later.keys()])].flatMap(key => {
        const left: Operation | undefined = earlier.get(key);
        const right: Operation | undefined = later.get(key);

        return JSON.stringify(left) === JSON.stringify(right)
            ? []
            : [{key, path: formatPath((right ?? left)?.path ?? []), before: left, after: right}];
    });
}
