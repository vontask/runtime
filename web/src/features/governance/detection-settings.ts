import type {Schema} from "@/api/client";

import {parseKey, writeKey, type Problems} from "./loop-settings";
import {isPattern} from "./path-pattern";

type Settings = Schema<"DetectionSettings">;
type Rule = Schema<"DetectionRule">;

export interface RuleDraft {
    readonly id: string;
    readonly pattern: string;
    /** Fields separated by dots. Empty covers the whole file. */
    readonly key: string;
    readonly treatment: Schema<"DetectionTreatment">;
    readonly variable: string;
    readonly reason: string;
}

export interface DetectionDraft {
    /** `inherit` leaves the decision to the policies above. */
    readonly intake: Schema<"DetectionIntake"> | "inherit";
    readonly rules: readonly RuleDraft[];
}

const KEY_LIMIT = 20;

/** Names that agents supply themselves, which start with this. */
const RESERVED = "runtime.";

export function readDetection(settings: Settings | undefined): DetectionDraft {
    return {
        intake: settings?.intake ?? "inherit",
        rules: (settings?.rules ?? []).map(({pattern, key, treatment, variable, reason}, index) => ({
            id: `detection-${index}`,
            pattern,
            key: key === undefined ? "" : writeKey(key),
            treatment,
            variable: variable ?? "",
            reason,
        })),
    };
}

export function writeDetection({intake, rules}: DetectionDraft): Settings {
    return {
        rules: rules.map(({pattern, key, treatment, variable, reason}): Rule => ({
            pattern: pattern.trim(),
            ...(key.trim() === "" ? {} : {key: [...parseKey(key.trim())]}),
            treatment,
            ...(treatment === "secret" && variable.trim() !== "" ? {variable: variable.trim()} : {}),
            reason: reason.trim(),
        })),
        ...(intake === "inherit" ? {} : {intake}),
    };
}

/** Whether the rules exempt anything, which lets everyone who reads the configuration read the value. */
export function exemptsValues({rules}: Pick<DetectionDraft, "rules">): boolean {
    return rules.some(({treatment}) => treatment === "ordinary");
}

/** An exception with a wildcard cannot overrule a finding that is certain. */
export function isBroad({pattern, key}: Pick<RuleDraft, "pattern" | "key">): boolean {
    return /[*?[]/u.test(pattern) || parseKey(key.trim()).some(field => field === "*" || field === "**");
}

function checkRule({pattern, key, treatment, variable, reason}: RuleDraft): string | undefined {
    const fields: readonly string[] = key.trim() === "" ? [] : parseKey(key.trim());
    const name: string = variable.trim();

    if (!isPattern(pattern.trim())) {
        return "Enter a file or a pattern such as config/*.yml, without a leading slash.";
    }

    if (fields.includes("") || fields.length > KEY_LIMIT) {
        return `Name the key from the root of the file with dots between its fields, at most ${KEY_LIMIT} of them.`;
    }

    if (treatment === "secret" && name !== "" && (!/^[a-z0-9-]+(?:\.[a-z0-9-]+)*$/u.test(name)
        || name.startsWith(RESERVED))) {
        return "Name the variable with lowercase letters, digits, hyphens, and dots. Names below runtime are reserved.";
    }

    return reason.trim() === "" ? "Say why the rule is needed." : undefined;
}

export function checkDetection({intake, rules}: DetectionDraft): Problems {
    const problems: Record<string, string> = {};

    for (const rule of rules) {
        const problem: string | undefined = checkRule(rule);

        if (problem !== undefined) {
            problems[rule.id] = problem;
        }
    }

    if (intake === "inherit" && rules.length === 0) {
        problems["rules"] = "Add a rule, or choose what happens to new content.";
    }

    return problems;
}
