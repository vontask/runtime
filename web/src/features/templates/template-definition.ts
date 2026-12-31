import type {Schema} from "@/api/client";
import {isFields, type Fields} from "@/features/configuration/workload-layers";

import type {Variable} from "./variable-values";

export type Definition = Schema<"TemplateDefinition">;

/** Neutral values for every part, so that a first version does not start from an empty page. */
export const STARTER: Definition = {
    workload: {
        image: "",
        command: [],
        mount: "/data",
        resources: {memoryBytes: 536_870_912},
        readiness: {kind: "running"},
    },
    files: [],
    variables: [{name: "greeting", title: "Greeting", type: "text", default: "Hello"}],
};

const PARTS: ReadonlySet<string> = new Set(["workload", "files", "variables", "protected"]);

/** Reads what somebody wrote, or says what is wrong with it. The server applies the complete rules. */
export function parseDefinition(text: string): Definition | string {
    let value: unknown;

    try {
        value = JSON.parse(text);
    } catch (exception) {
        return exception instanceof Error ? exception.message : "This is not valid JSON.";
    }

    if (!isFields(value)) {
        return "A definition must be a JSON object.";
    }

    const unknown: string | undefined = Object.keys(value).find(name => !PARTS.has(name));

    if (unknown !== undefined) {
        return "A definition has the parts workload, files, variables, and protected, and none that is called "
            + `${unknown}.`;
    }

    if (value["workload"] !== undefined && !isFields(value["workload"])) {
        return "The workload must be a JSON object.";
    }

    const [broken] = ["files", "variables", "protected"].filter(name => {
        const part: unknown = value[name] ?? [];

        return !Array.isArray(part) || !part.every(isFields);
    });

    return broken === undefined ? value : `The ${broken} must be a list of JSON objects.`;
}

export interface Violation {
    readonly path: string;
    readonly message: string;
}

/** Reads the violations that the server lists when it refuses a definition or a configuration. */
export function readViolations(details: Readonly<Record<string, unknown>>): readonly Violation[] {
    const {violations} = details;

    return (Array.isArray(violations) ? violations : []).filter(isFields).map(({path, message}) => ({
        path: typeof path === "string" ? path : "",
        message: typeof message === "string" ? message : "",
    }));
}

export interface Comparison {
    readonly added: readonly Variable[];
    readonly removed: readonly Variable[];
    /** Runs the installation again on the next deployment. */
    readonly installs: boolean;
    /** Runs the upgrade procedure once, while the application is stopped. */
    readonly upgrades: boolean;
}

/** Says what moving from one version to another asks of an application. The draft shows the exact differences. */
export function compareDefinitions(before: Definition, after: Definition): Comparison {
    const {variables: former = [], workload: old = {}} = before;
    const {variables: latter = [], workload: next = {}} = after;
    const known: ReadonlySet<string> = new Set(former.map(({name}) => name));
    const kept: ReadonlySet<string> = new Set(latter.map(({name}) => name));

    return {
        added: latter.filter(({name}) => !known.has(name)),
        removed: former.filter(({name}) => !kept.has(name)),
        installs: next["install"] !== undefined
            && JSON.stringify(next["install"]) !== JSON.stringify(old["install"]),
        upgrades: next["upgrade"] !== undefined,
    };
}

export interface Pin {
    readonly id: string;
    readonly version: number;
}

/** The template version that a workload pins. */
export function readPin(workload: Fields): Pin | undefined {
    const {template} = workload;

    if (!isFields(template)) {
        return undefined;
    }

    const {id, version} = template;

    return typeof id === "string" && typeof version === "number" ? {id, version} : undefined;
}

/** Removes a pin in a workload layer without changing anything else that the layer sets. */
export function removePin(workload: unknown): Fields {
    return {...(isFields(workload) ? workload : {}), template: null};
}
