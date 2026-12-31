import type {Schema} from "@/api/client";

export type Variable = Schema<"TemplateVariable">;

/** What somebody entered for one variable. Empty text and an empty identifier leave the variable unset. */
export interface ValueDraft {
    readonly text: string;
    readonly secretId: string;
}

export type ValueDrafts = Readonly<Record<string, ValueDraft>>;

export interface WrittenValues {
    readonly values: readonly Schema<"TemplateValue">[];
    /** Sentences that say how to correct a value, keyed by the variable's name. */
    readonly problems: Readonly<Record<string, string>>;
    /** Titles of the variables that still need a value. */
    readonly missing: readonly string[];
}

const EMPTY: ValueDraft = {text: "", secretId: ""};

const INTEGER = /^[+-]?\d+$/;
const NUMBER = /^[+-]?(\d+\.?\d*|\.\d+)(e[+-]?\d+)?$/i;

const LARGEST = 2n ** 63n - 1n;
const SMALLEST = -(2n ** 63n);

export function readDraft(drafts: ValueDrafts, name: string): ValueDraft {
    return drafts[name] ?? EMPTY;
}

export function nameVariable({name, title = ""}: Variable): string {
    return title === "" ? name : title;
}

/** A required variable without a default is the only one that somebody has to fill in. */
export function needsValue({required, default: fallback = ""}: Variable): boolean {
    return required === true && fallback === "";
}

/** Describes a pair of optional limits, such as "from 1 to 10" or "at most 20". */
function describeRange(least: number | undefined, most: number | undefined): string | undefined {
    if (least !== undefined && most !== undefined) {
        return `from ${least} to ${most}`;
    }

    if (least !== undefined) {
        return `at least ${least}`;
    }

    return most === undefined ? undefined : `at most ${most}`;
}

/** The rules of a variable as one or more sentences, or nothing when any text will do. */
export function describeRules(variable: Variable): string {
    const {type, minimum, maximum, minLength, maxLength, pattern = "", choices = []} = variable;

    switch (type) {
        case "integer":
        case "number": {
            const noun: string = type === "integer" ? "whole number" : "number";
            const range: string | undefined = describeRange(minimum, maximum);

            return range === undefined ? `Any ${noun}.` : `A ${noun}, ${range}.`;
        }

        case "boolean":
            return "Either true or false.";
        case "choice":
            return choices.length === 1 ? `Only ${choices[0]}.` : `One of ${choices.join(", ")}.`;
        case "secret":
            return "A reference to a stored secret.";
        case "text": {
            const range: string | undefined = describeRange(minLength, maxLength);

            const parts: readonly string[] = [
                ...(range === undefined ? [] : [`${range.charAt(0).toUpperCase()}${range.slice(1)} characters.`]),
                ...(pattern === "" ? [] : [`It has to match ${pattern}`]),
            ];

            return parts.join(" ");
        }
    }
}

function matchesPattern(pattern: string, text: string): boolean {
    try {
        return new RegExp(pattern, "u").test(text);
    } catch {
        // The server uses another dialect of regular expressions, so only it can judge this pattern.
        return true;
    }
}

function checkRange({minimum, maximum}: Variable, value: number): string | undefined {
    const range: string | undefined = describeRange(minimum, maximum);
    const outside: boolean = value < (minimum ?? -Infinity) || value > (maximum ?? Infinity);

    return outside && range !== undefined ? `Enter a number ${range.replace(/^at/, "of at")}.` : undefined;
}

/** Says why the server would refuse a value. Empty text is never wrong, because it leaves the variable unset. */
export function checkValue(variable: Variable, text: string): string | undefined {
    const {type, minLength = 0, maxLength = Infinity, pattern = "", choices = []} = variable;

    if (text === "") {
        return undefined;
    }

    switch (type) {
        case "integer":
            return INTEGER.test(text) && BigInt(text.replace("+", "")) <= LARGEST
                && BigInt(text.replace("+", "")) >= SMALLEST
                ? checkRange(variable, Number(text))
                : "Enter a whole number.";
        case "number":
            return NUMBER.test(text) && Number.isFinite(Number(text))
                ? checkRange(variable, Number(text))
                : "Enter a number, such as 2.5.";
        case "boolean":
            return ["true", "false", "1", "0"].includes(text) ? undefined : "Choose true or false.";
        case "choice":
            return choices.includes(text) ? undefined : "Choose one of the values in the list.";
        case "secret":
            return "Choose a stored secret instead of entering its value.";
        case "text": {
            const length: number = [...text].length;

            if (length < minLength) {
                return `Enter at least ${minLength} characters.`;
            }

            if (length > maxLength) {
                return `Enter at most ${maxLength} characters. This text has ${length}.`;
            }

            return matchesPattern(pattern, text) ? undefined : `This text has to match the pattern ${pattern}`;
        }
    }
}

/** Collects what was entered. A variable that was left alone is not written, so it keeps following the template. */
export function writeValues(variables: readonly Variable[], drafts: ValueDrafts): WrittenValues {
    const values: Schema<"TemplateValue">[] = [];
    const problems: Record<string, string> = {};
    const missing: string[] = [];

    for (const variable of variables) {
        const {name, type} = variable;
        const {text, secretId} = readDraft(drafts, name);
        const vacant: boolean = type === "secret" ? secretId === "" : text === "";
        const problem: string | undefined = type === "secret" ? undefined : checkValue(variable, text);

        if (problem !== undefined) {
            problems[name] = problem;
        }

        if (!vacant) {
            values.push({name, source: type === "secret" ? {secret: {id: secretId}} : {literal: text}});
        } else if (needsValue(variable)) {
            missing.push(nameVariable(variable));
        }
    }

    return {values, problems, missing};
}
