import type {Schema} from "@/api/client";

import {isPattern} from "./path-pattern";

type Settings = Schema<"LoopSettings">;
type Source = Schema<"PolicySource">;
type Policy = Schema<"Policy">;

/** What a policy does where nobody chose anything else. */
export const LOOP_DEFAULTS = {
    mode: "observe",
    drift: "tolerate",
    followUp: "escalate",
    destination: "environment",
    apply: "manual",
    settleSeconds: 3,
    representation: "patch",
    assets: false,
    credentials: "protect",
    churn: {changes: 5, windowMinutes: 60, quietMinutes: 30},
    loss: {files: 5, percent: 50},
    freshnessHours: 24,
    noncompliance: {action: "continue"},
} as const satisfies Settings;

/** Every setting with its default, so that a form shows what applies instead of empty fields. */
export function completeSettings(settings: Settings = {}): Settings & typeof LOOP_DEFAULTS {
    return {...LOOP_DEFAULTS, ...settings} as Settings & typeof LOOP_DEFAULTS;
}

export interface VolatileDraft {
    readonly id: string;
    readonly path: string;
    /** Fields separated by dots, as people write them. */
    readonly key: string;
    readonly reason: string;
}

export type DiscoveryEffect = "list" | "content" | "adopt" | "exclude";

export interface DiscoveryDraft {
    readonly id: string;
    readonly pattern: string;
    readonly effect: DiscoveryEffect;
}

/** What a form holds, with numbers as people type them. */
export interface LoopDraft {
    readonly mode: Schema<"LoopMode">;
    readonly drift: Schema<"LoopDrift">;
    readonly limited: boolean;
    readonly toleranceMinutes: string;
    readonly followUp: Schema<"LoopFollowUp">;
    readonly destination: Schema<"LoopDestination">;
    readonly apply: Schema<"LoopApply">;
    readonly settleSeconds: string;
    readonly representation: Schema<"LoopRepresentation">;
    readonly assets: boolean;
    readonly credentials: Schema<"LoopCredentials">;
    readonly churnChanges: string;
    readonly churnWindow: string;
    readonly churnQuiet: string;
    readonly lossFiles: string;
    readonly lossPercent: string;
    readonly freshnessHours: string;
    readonly response: Schema<"LoopResponse">;
    readonly graceMinutes: string;
    readonly volatile: readonly VolatileDraft[];
    readonly discovery: readonly DiscoveryDraft[];
}

type NumberField = "toleranceMinutes" | "settleSeconds" | "churnChanges" | "churnWindow" | "churnQuiet" | "lossFiles"
    | "lossPercent" | "freshnessHours" | "graceMinutes";

/** What the server accepts for each number. */
const BOUNDS: Readonly<Record<NumberField, readonly [number, number]>> = {
    toleranceMinutes: [1, 43_200],
    settleSeconds: [2, 3600],
    churnChanges: [2, 100],
    churnWindow: [1, 1440],
    churnQuiet: [1, 1440],
    lossFiles: [1, 100_000],
    lossPercent: [1, 100],
    freshnessHours: [1, 8760],
    graceMinutes: [1, 43_200],
};

const REASON_LIMIT = 500;

const KEY_LIMIT = 20;

/** Splits a key at its dots. A backslash keeps a dot, because field names can contain one. */
export function parseKey(text: string): readonly string[] {
    const fields: string[] = [];

    let field = "";

    for (let index = 0; index < text.length; index++) {
        if (text[index] === "\\" && index + 1 < text.length) {
            index++;
            field += text[index];
        } else if (text[index] === ".") {
            fields.push(field);
            field = "";
        } else {
            field += text[index];
        }
    }

    return [...fields, field];
}

export function writeKey(fields: readonly string[]): string {
    return fields.map(field => field.replace(/[\\.]/gu, "\\$&")).join(".");
}

export function readEffect({exclude, content, adopt}: Schema<"LoopDiscoveryRule">): DiscoveryEffect {
    if (exclude === true) {
        return "exclude";
    }

    if (adopt === true) {
        return "adopt";
    }

    return content === true ? "content" : "list";
}

export function readSettings(settings: Settings | undefined): LoopDraft {
    const complete = completeSettings(settings);
    const {churn, loss, noncompliance}: Settings = complete;

    return {
        mode: complete.mode,
        drift: complete.drift,
        limited: settings?.toleranceMinutes !== undefined,
        toleranceMinutes: String(settings?.toleranceMinutes ?? 60),
        followUp: complete.followUp,
        destination: complete.destination,
        apply: complete.apply,
        settleSeconds: String(complete.settleSeconds),
        representation: complete.representation,
        assets: complete.assets,
        credentials: complete.credentials,
        churnChanges: String(churn.changes),
        churnWindow: String(churn.windowMinutes),
        churnQuiet: String(churn.quietMinutes),
        lossFiles: String(loss.files),
        lossPercent: String(loss.percent),
        freshnessHours: String(complete.freshnessHours),
        response: noncompliance.action,
        graceMinutes: String(noncompliance.afterMinutes ?? 60),
        volatile: (settings?.volatile ?? []).map(({path, key, reason}, index) => ({
            id: `volatile-${index}`,
            path,
            key: writeKey(key),
            reason,
        })),
        discovery: (settings?.discovery?.rules ?? []).map((rule, index) => ({
            id: `discovery-${index}`,
            pattern: rule.pattern,
            effect: readEffect(rule),
        })),
    };
}

/** Whether the running file is replaced or left has a meaning in this mode. */
export function choosesDrift(mode: Schema<"LoopMode">): boolean {
    return mode !== "authoritative" && mode !== "disabled";
}

function usesLimit({mode, drift, limited}: LoopDraft): boolean {
    return choosesDrift(mode) && drift === "tolerate" && limited;
}

function pickDrift({mode, drift}: LoopDraft): Schema<"LoopDrift"> {
    if (mode === "authoritative") {
        return "restore";
    }

    return mode === "disabled" ? "tolerate" : drift;
}

export function writeDiscovery(rules: readonly DiscoveryDraft[]): Schema<"LoopDiscoveryRule">[] {
    return rules.map(({pattern, effect}) => ({
        pattern: pattern.trim(),
        exclude: effect === "exclude",
        content: effect === "content" || effect === "adopt",
        adopt: effect === "adopt",
    }));
}

/** States every setting, so that a policy keeps its meaning if a default changes one day. */
export function writeSettings(draft: LoopDraft): Settings {
    const {response} = draft;

    return {
        mode: draft.mode,
        drift: pickDrift(draft),
        ...(usesLimit(draft) ? {toleranceMinutes: Number(draft.toleranceMinutes)} : {}),
        followUp: draft.followUp,
        destination: draft.destination,
        apply: draft.apply,
        settleSeconds: Number(draft.settleSeconds),
        volatile: draft.volatile.map(({path, key, reason}) => ({
            path: path.trim(),
            key: [...parseKey(key.trim())],
            reason: reason.trim(),
        })),
        churn: {
            changes: Number(draft.churnChanges),
            windowMinutes: Number(draft.churnWindow),
            quietMinutes: Number(draft.churnQuiet),
        },
        loss: {files: Number(draft.lossFiles), percent: Number(draft.lossPercent)},
        freshnessHours: Number(draft.freshnessHours),
        noncompliance: {
            action: response,
            ...(response === "continue" ? {} : {afterMinutes: Number(draft.graceMinutes)}),
        },
        representation: draft.representation,
        assets: draft.assets,
        credentials: draft.credentials,
        ...(draft.discovery.length === 0 ? {} : {discovery: {rules: writeDiscovery(draft.discovery)}}),
    };
}

export interface RulePlace {
    readonly environmentId: string | undefined;
    readonly path: string | undefined;
}

/** Problems by the name of a field, or by the ID of a rule. */
export type Problems = Readonly<Record<string, string>>;

function checkVolatile({path, key, reason}: VolatileDraft): string | undefined {
    const fields: readonly string[] = parseKey(key.trim());

    if (!isPattern(path.trim())) {
        return "Enter a file or a pattern such as config/*.yml, without a leading slash.";
    }

    if (fields.includes("") || fields.length > KEY_LIMIT) {
        return `Name the key from the root of the file with dots between its fields, at most ${KEY_LIMIT} of them.`;
    }

    if (fields.every(field => field === "*")) {
        return "Name at least one field, because * alone would leave out whole files.";
    }

    return reason.trim() === "" || reason.length > REASON_LIMIT ? "Say why the key changes by itself." : undefined;
}

export function checkDraft(draft: LoopDraft, {environmentId, path}: RulePlace): Problems {
    const problems: Record<string, string> = {};

    for (const [field, [least, most]] of Object.entries(BOUNDS) as [NumberField, readonly [number, number]][]) {
        const text: string = draft[field].trim();
        const value: number = Number(text);

        const unused: boolean = (field === "toleranceMinutes" && !usesLimit(draft))
            || (field === "graceMinutes" && draft.response === "continue");

        if (!unused && (!/^\d+$/u.test(text) || value < least || value > most)) {
            problems[field] = `Enter a whole number from ${least} to ${most.toLocaleString("en-AU")}.`;
        }
    }

    for (const rule of draft.volatile) {
        const problem: string | undefined = checkVolatile(rule);

        if (problem !== undefined) {
            problems[rule.id] = problem;
        }
    }

    for (const {id, pattern, effect} of draft.discovery) {
        if (!isPattern(pattern.trim())) {
            problems[id] = "Enter a pattern such as plugins/**, without a leading slash.";
        } else if (effect === "adopt" && environmentId === undefined) {
            problems[id] = "Only a policy for one environment or instance can import files by itself.";
        }
    }

    if (draft.discovery.length > 0 && path !== undefined) {
        problems["discovery"] = "A policy limited to a path cannot have discovery rules.";
    }

    if (draft.credentials === "adopt" && environmentId === undefined) {
        problems["credentials"] = "Only a policy for one environment or instance can adopt credentials.";
    }

    return problems;
}

/** Whether the settings let Loop publish without a person, which asks for the right to publish. */
export function publishesAlone({mode, discovery}: Pick<Settings, "mode" | "discovery">): boolean {
    return mode === "direct" || (discovery?.rules.some(({adopt}) => adopt === true) ?? false);
}

export type SettingName = "mode" | "drift" | "destination" | "apply" | "credentials" | "representation" | "assets"
    | "settleSeconds" | "volatile" | "churn" | "loss" | "freshnessHours" | "noncompliance";

export interface TracedSetting {
    readonly name: SettingName;
    /** Undefined where the reader cannot see which policy decides. */
    readonly policy: Policy | undefined;
    readonly mandatory: boolean;
}

/** Settings that a mandatory policy replaces beneath it. */
const FIXED: ReadonlySet<SettingName> = new Set(["mode", "drift"]);

/** Settings that concern a whole instance, so a policy for a few files does not decide them. */
const WHOLE: ReadonlySet<SettingName> = new Set(["loss", "freshnessHours", "noncompliance"]);

/** Settings that a mandatory policy can only make stricter. */
const LIMITS: ReadonlySet<SettingName> = new Set(["freshnessHours", "noncompliance"]);

const TRACED: readonly SettingName[] = [
    "mode", "drift", "destination", "apply", "credentials", "representation", "assets", "settleSeconds", "volatile",
    "churn", "loss", "freshnessHours", "noncompliance",
];

function equalSettings(left: unknown, right: unknown): boolean {
    return JSON.stringify(left) === JSON.stringify(right);
}

/** Finds the policy behind each setting in effect. The sources are ordered from the most specific one. */
export function traceSettings({loop, sources}: Schema<"EffectivePolicy">): readonly TracedSetting[] {
    if (loop === undefined) {
        return [];
    }

    const applied: readonly Policy[] = sources.filter((source: Source) => source.applies).map(({policy}) => policy);
    const mandatory: readonly Policy[] = applied.filter(({settings}) => settings.mandatory);
    const chosen: Policy | undefined = sources[0]?.policy;
    const whole: Policy | undefined = sources.find(({policy}) => policy.path === undefined)?.policy ?? chosen;

    return TRACED.map(name => {
        const usual: Policy | undefined = WHOLE.has(name) ? whole : chosen;

        // The outermost mandatory policy wins.
        const imposed: Policy | undefined = FIXED.has(name) ? mandatory.at(-1) : undefined;

        const stricter: Policy | undefined = LIMITS.has(name)
            && !equalSettings(usual?.settings.loop?.[name], loop[name])
            ? mandatory.find(({settings}) => equalSettings(settings.loop?.[name], loop[name]))
            : undefined;

        const policy: Policy | undefined = imposed ?? stricter ?? usual;

        return {name, policy, mandatory: policy?.settings.mandatory ?? false};
    });
}

export interface InheritedRule extends Schema<"LoopDiscoveryRule"> {
    readonly policy: Policy;
}

interface RuleLayers {
    readonly before: readonly InheritedRule[];
    /** Exclusions of mandatory policies, which nothing beneath can undo. */
    readonly after: readonly InheritedRule[];
}

/** The discovery rules of other policies at a place, in the order in which they count. */
export function layerRules(sources: readonly Source[], ownId: string | undefined): RuleLayers {
    const rules: readonly InheritedRule[] = [...sources]
        .reverse()
        .filter(({policy}) => policy.id !== ownId)
        .flatMap(({policy}) => (policy.settings.loop?.discovery?.rules ?? []).map(rule => ({...rule, policy})));

    const isFinal = ({exclude, policy}: InheritedRule): boolean => exclude === true && policy.settings.mandatory;

    return {before: rules.filter(rule => !isFinal(rule)), after: rules.filter(isFinal)};
}
