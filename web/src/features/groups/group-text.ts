import type {Schema} from "@/api/client";
import {nameRole} from "@/features/settings/roles";

type Rule = Schema<"GroupRule">;

const EITHER = new Intl.ListFormat("en-AU", {type: "disjunction"});
const ALL = new Intl.ListFormat("en-AU");

export function countNoun(count: number, noun: string): string {
    return count === 1 ? `1 ${noun}` : `${count.toLocaleString("en-AU")} ${noun}s`;
}

/** Names where something lives, which the reader may not be allowed to see. */
export function describeHome(home: Schema<"ScopeReference"> | undefined, workspace: string): string {
    if (home === undefined) {
        return "Belongs to a group you cannot see";
    }

    return `Belongs to ${home.kind === "root" ? workspace : home.name}`;
}

export interface RuleNames {
    readonly nameApplication: (scopeId: string) => string | undefined;
    readonly nameEnvironment: (environmentId: string) => string | undefined;
}

function listNames(ids: readonly string[], find: (id: string) => string | undefined, noun: string): string {
    const known: readonly string[] = ids.map(find).filter(name => name !== undefined);
    const hidden: number = ids.length - known.length;

    return EITHER.format([...known, ...(hidden === 0 ? [] : [`${countNoun(hidden, noun)} you cannot see`])]);
}

/** Completes "Every instance". */
export function describeRule(rule: Rule, {nameApplication, nameEnvironment}: RuleNames): string {
    const {applicationIds = [], environmentIds = [], providers = [], labels = {}} = rule;
    const pairs: readonly string[] = Object.entries(labels).map(([key, value]) => `${key}=${value}`);

    return [
        applicationIds.length === 0 ? "" : `of ${listNames(applicationIds, nameApplication, "application")}`,
        environmentIds.length === 0 ? "" : `in ${listNames(environmentIds, nameEnvironment, "environment")}`,
        providers.length === 0 ? "" : `on ${EITHER.format(providers)}`,
        pairs.length === 0 ? "" : `labelled ${ALL.format(pairs)}`,
    ].filter(part => part !== "").join(" ");
}

/** What a change does to one grant, with a part for each kind of effect that it has. */
export function describeEffects(grant: Schema<"GrantDifference">): readonly string[] {
    const {whole, approved, waiting, ending, role, roleName} = grant;

    return [
        whole === 0 ? "" : `receives the whole ${nameRole(role, roleName)} role on ${countNoun(whole, "instance")}`,
        approved === 0 ? "" : `can use ${countNoun(approved, "included instance")} at once`,
        waiting === 0 ? "" : `waits for approval on ${countNoun(waiting, "included instance")}`,
        ending === 0 ? "" : `loses access to ${countNoun(ending, "instance")}`,
    ].filter(part => part !== "");
}

/** Labels as somebody types them, one on each line. */
export function writeLabels(labels: Schema<"Labels"> | undefined): string {
    return Object.entries(labels ?? {}).map(([key, value]) => `${key}=${value}`).join("\n");
}

/** Returns undefined when a line is not a key and a value. */
export function parseLabels(text: string): Record<string, string> | undefined {
    const labels: Record<string, string> = {};

    for (const line of text.split("\n").map(item => item.trim()).filter(item => item !== "")) {
        const [, key = "", value = ""] = /^([^=]*)=(.*)$/.exec(line) ?? [];

        if (key.trim() === "") {
            return undefined;
        }

        labels[key.trim()] = value.trim();
    }

    return labels;
}

export function parseList(text: string): string[] {
    return [...new Set(text.split(",").map(item => item.trim()).filter(item => item !== ""))];
}
