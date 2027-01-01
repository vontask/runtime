import {useQuery} from "@tanstack/react-query";

import type {Operation} from "@/features/configuration/patch-path";

import {readOperations} from "./change-keys";
import type {LiveChange} from "./loop-text";

/** The values of a structured source, or undefined where this dashboard cannot read its format or its text. */
export async function parseSource(path: string, text: string): Promise<unknown> {
    try {
        if (/\.json$/iu.test(path)) {
            return JSON.parse(text);
        }

        if (/\.ya?ml$/iu.test(path)) {
            const {parse} = await import("yaml");

            return parse(text, {logLevel: "error"});
        }
    } catch {
        // The source text stays available, and its keys are shown without their former values.
    }

    return undefined;
}

function isMapping(value: unknown): value is Readonly<Record<string, unknown>> {
    return typeof value === "object" && value !== null && !Array.isArray(value);
}

/**
 * Adds the released value to each operation. The server stores the patch of a live change without the values that it
 * replaces, so they are looked up in the released source. Places inside lists stay unknown.
 */
export function restoreGuards(operations: readonly Operation[], source: unknown): readonly Operation[] {
    if (!isMapping(source)) {
        return operations;
    }

    return operations.map(operation => {
        if (operation.expect !== undefined || operation.expectAbsent === true || operation.op === "append") {
            return operation;
        }

        let value: unknown = source;

        for (const segment of operation.path) {
            if (typeof segment !== "string" || !isMapping(value)) {
                return operation;
            }

            if (!Object.hasOwn(value, segment)) {
                return {...operation, expectAbsent: true};
            }

            value = value[segment];
        }

        return {...operation, expect: value};
    });
}

interface SourcedOperations {
    readonly operations: readonly Operation[];
    /** False while the released values are still being read. */
    readonly settled: boolean;
}

/** The operations of a change together with the released values that they replace. */
export function useOperations({id, path, detail}: LiveChange): SourcedOperations {
    const operations: readonly Operation[] = readOperations(detail?.patch);
    const before: string | undefined = detail?.before;
    const enabled: boolean = operations.length > 0 && before !== undefined;

    const {data, isPending} = useQuery({
        queryKey: ["source", id, path, before],
        queryFn: async () => ({source: await parseSource(path, before ?? "")}),
        enabled,
        staleTime: Number.POSITIVE_INFINITY,
    });

    return {operations: restoreGuards(operations, data?.source), settled: !enabled || !isPending};
}
