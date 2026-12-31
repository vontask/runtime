import type {Schema} from "@/api/client";
import {formatPath, formatValue, type Operation} from "@/features/configuration/patch-path";

/** Either the patch of a live change or that of an entry, which the API describes differently. */
export type LoopPatch = Schema<"LoopDetail">["patch"] | Schema<"PatchDocument">;

/** A value at one key. An absent key and an unknown value are different things, and neither is null. */
export type KeyValue =
    | {readonly kind: "value"; readonly value: unknown}
    | {readonly kind: "absent"}
    | {readonly kind: "unknown"};

export type KeyEffect = "sets" | "appends" | "removes" | "inherits";

export interface KeyChange {
    readonly path: string;
    /** What the key would have without the application's own setting. */
    readonly inherited: KeyValue;
    readonly former: KeyValue;
    readonly current: KeyValue;
    readonly effect: KeyEffect;
}

const ABSENT: KeyValue = {kind: "absent"};
const UNKNOWN: KeyValue = {kind: "unknown"};

export function readOperations(patch: LoopPatch): readonly Operation[] {
    const operations: unknown = (patch as {readonly operations?: unknown} | undefined)?.operations;

    return Array.isArray(operations) ? operations as readonly Operation[] : [];
}

/** What an operation says it was written against. */
function readGuard({expect, expectAbsent}: Operation): KeyValue {
    if (expectAbsent === true) {
        return ABSENT;
    }

    return expect === undefined ? UNKNOWN : {kind: "value", value: expect};
}

function readResult({op, value}: Operation): KeyValue {
    return op === "remove" ? ABSENT : {kind: "value", value};
}

export function equalValues(left: KeyValue, right: KeyValue): boolean {
    return left.kind !== "unknown" && JSON.stringify(left) === JSON.stringify(right);
}

/** Whether an operation on one path also decides the other. */
function overlaps(left: readonly unknown[], right: readonly unknown[]): boolean {
    const length: number = Math.min(left.length, right.length);

    return JSON.stringify(left.slice(0, length)) === JSON.stringify(right.slice(0, length));
}

/** Without an own setting at the destination, what the release held was inherited. */
function findInherited(operation: Operation, own: readonly Operation[]): KeyValue {
    const setting: Operation | undefined = own.find(({path}) => overlaps(path, operation.path));

    if (setting === undefined) {
        return readGuard(operation);
    }

    return setting.path.length === operation.path.length && setting.op !== "append" ? readGuard(setting) : UNKNOWN;
}

function chooseEffect(operation: Operation, inherited: KeyValue): KeyEffect {
    if (operation.op === "append") {
        return "appends";
    }

    if (equalValues(readResult(operation), inherited)) {
        return "inherits";
    }

    return operation.op === "remove" ? "removes" : "sets";
}

/**
 * Says for each changed key what the configuration would hold. The API returns the change against the released source,
 * so what is inherited follows from the settings that the destination has of its own.
 */
export function explainKeys(operations: readonly Operation[], own: readonly Operation[]): readonly KeyChange[] {
    return operations.map(operation => {
        const inherited: KeyValue = findInherited(operation, own);

        return {
            path: formatPath(operation.path),
            inherited,
            former: readGuard(operation),
            current: readResult(operation),
            effect: chooseEffect(operation, inherited),
        };
    });
}

export function writeValue(value: KeyValue): string {
    switch (value.kind) {
        case "value":
            return formatValue(value.value);
        case "absent":
            return "Not set";
        case "unknown":
            return "Unknown";
    }
}

/** Names a key as the API names a conflict, with its fields joined by dots. */
export function joinKey({path}: Operation): string {
    return path.map(segment => typeof segment === "string" ? segment : JSON.stringify(segment)).join(".");
}

/** The value that a change gives to a key. */
export function findValue(operations: readonly Operation[], key: string): KeyValue {
    const operation: Operation | undefined = operations.find(item => joinKey(item) === key);

    return operation === undefined ? UNKNOWN : readResult(operation);
}

/** The value that a key had in the release. */
export function findFormer(operations: readonly Operation[], key: string): KeyValue {
    const operation: Operation | undefined = operations.find(item => joinKey(item) === key);

    return operation === undefined ? UNKNOWN : readGuard(operation);
}
