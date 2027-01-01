// @vitest-environment node
import {describe, expect, it} from "vitest";

import type {Schema} from "@/api/client";
import {
    checkDetection,
    exemptsValues,
    isBroad,
    readDetection,
    writeDetection,
    type RuleDraft,
} from "@/features/governance/detection-settings";
import {amendSettings, canExempt, quotePath} from "@/features/governance/exception-dialog";
import {
    checkDraft,
    layerRules,
    LOOP_DEFAULTS,
    parseKey,
    publishesAlone,
    readSettings,
    traceSettings,
    writeKey,
    writeSettings,
    type LoopDraft,
} from "@/features/governance/loop-settings";
import {findDecisive, isPattern, matchPath} from "@/features/governance/path-pattern";

const ANYWHERE = {environmentId: undefined, path: undefined};

const PRODUCTION = {environmentId: "production", path: undefined};

function draft(changes: Partial<LoopDraft> = {}): LoopDraft {
    return {...readSettings(undefined), ...changes};
}

describe("path patterns", () => {
    it.each([
        ["", "any/file.yml", true],
        ["*.yml", "config.yml", true],
        ["*.yml", "config/server.yml", false],
        ["config/**", "config", true],
        ["config/**", "config/a/b.yml", true],
        ["**/secret.yml", "secret.yml", true],
        ["a/**/b/*.txt", "a/b/x/b/c.txt", true],
        ["a/**/b", "a/b/c", false],
        ["file-[0-9].txt", "file-7.txt", true],
        ["file-[^0-9].txt", "file-7.txt", false],
        ["\\*.yml", "*.yml", true],
        ["\\*.yml", "a.yml", false],
        ["a+(b).yml", "a+(b).yml", true],
    ])("%s against %s", (pattern, path, matches) => {
        expect(matchPath(pattern, path)).toBe(matches);
    });

    it("are refused when a segment can match nothing", () => {
        for (const pattern of ["", "/config", "config/", "a//b", "../a", "./a", "[", "[]", "a\\", "a\0"]) {
            expect(isPattern(pattern)).toBe(false);
        }

        expect(isPattern("plugins/**/config.[yj]*")).toBe(true);
    });

    it("let the last matching rule decide", () => {
        const rules = [{pattern: "plugins/**"}, {pattern: "plugins/cache/**"}, {pattern: ""}];

        expect(findDecisive(rules, "plugins/cache/x")).toBe(rules[1]);
        expect(findDecisive(rules, "plugins/kits.yml")).toBe(rules[0]);
        expect(findDecisive(rules, "world/level.dat")).toBeUndefined();
    });
});

describe("a Loop policy", () => {
    it("survives being read and written without a change", () => {
        const settings: Schema<"LoopSettings"> = {
            ...LOOP_DEFAULTS,
            mode: "proposal",
            drift: "tolerate",
            toleranceMinutes: 90,
            volatile: [{path: "stats.yml", key: ["players", "a.b"], reason: "The application counts here."}],
            noncompliance: {action: "alert", afterMinutes: 30} as Schema<"LoopSettings">["noncompliance"] & object,
            discovery: {rules: [{pattern: "plugins/**", content: true, adopt: false, exclude: false}]},
        };

        expect(writeSettings(readSettings(settings))).toEqual(settings);
    });

    it("states its defaults, and leaves out numbers that have no meaning", () => {
        const written = writeSettings(draft({limited: false, toleranceMinutes: "x", graceMinutes: "x"}));

        expect(written).toEqual({...LOOP_DEFAULTS, volatile: []});
        expect(checkDraft(draft({limited: false, toleranceMinutes: "x", graceMinutes: "x"}), ANYWHERE)).toEqual({});
    });

    it("always replaces the running file when it is authoritative", () => {
        expect(writeSettings(draft({mode: "authoritative", drift: "escalate"})).drift).toBe("restore");
        expect(writeSettings(draft({mode: "disabled", drift: "restore"})).drift).toBe("tolerate");
    });

    it("keeps dots in the names of keys", () => {
        expect(parseKey("a.b\\.c.d")).toEqual(["a", "b.c", "d"]);
        expect(parseKey(writeKey(["x.y", "back\\slash"]))).toEqual(["x.y", "back\\slash"]);
    });

    it("names every number out of range", () => {
        const problems = checkDraft(draft({settleSeconds: "1", lossPercent: "101", churnChanges: "2.5"}), ANYWHERE);

        expect(Object.keys(problems).sort()).toEqual(["churnChanges", "lossPercent", "settleSeconds"]);
        expect(problems["settleSeconds"]).toBe("Enter a whole number from 2 to 3,600.");
    });

    it("refuses a volatile key that covers a whole file or says nothing", () => {
        const rule = {id: "v", path: "stats.yml", key: "players.*", reason: "It counts."};

        const check = (changes: object): string | undefined =>
            checkDraft(draft({volatile: [{...rule, ...changes}]}), ANYWHERE)["v"];

        expect(check({})).toBeUndefined();
        expect(check({key: "*"})).toContain("whole files");
        expect(check({key: "a..b"})).toContain("Name the key");
        expect(check({path: "/stats.yml"})).toContain("without a leading slash");
        expect(check({reason: " "})).toBe("Say why the key changes by itself.");
    });

    it("adopts by itself only for one environment, and discovers nothing below a path", () => {
        const adopting = draft({credentials: "adopt", discovery: [{id: "d", pattern: "a/**", effect: "adopt"}]});

        expect(Object.keys(checkDraft(adopting, ANYWHERE)).sort()).toEqual(["credentials", "d"]);
        expect(checkDraft(adopting, PRODUCTION)).toEqual({});
        expect(checkDraft(adopting, {...PRODUCTION, path: "a"})["discovery"]).toBeDefined();
    });

    it("publishes alone when it is direct or adopts files", () => {
        expect(publishesAlone({mode: "observe"})).toBe(false);
        expect(publishesAlone({mode: "direct"})).toBe(true);
        expect(publishesAlone({mode: "observe", discovery: {rules: [{pattern: "a", adopt: true}]}})).toBe(true);
    });
});

function source(id: string, loop: Schema<"LoopSettings">, rest: object = {}): Schema<"PolicySource"> {
    const {mandatory = false, ...policy} = rest as {mandatory?: boolean};

    return {
        applies: true,
        policy: {id, kind: "loop", scopeId: id, settings: {mandatory, loop}, ...policy},
    } as unknown as Schema<"PolicySource">;
}

describe("the effective Loop policy", () => {
    const named = (effective: object, name: string): string | undefined =>
        traceSettings(effective as Schema<"EffectivePolicy">).find(setting => setting.name === name)?.policy?.id;

    it("names the nearest policy, and the mandatory one that overrules it", () => {
        const near = source("near", {mode: "direct", drift: "tolerate", apply: "live", freshnessHours: 48});

        const above = source(
            "above",
            {mode: "observe", drift: "tolerate", apply: "manual", freshnessHours: 12},
            {mandatory: true},
        );

        const effective = {
            loop: {mode: "observe", drift: "tolerate", apply: "live", freshnessHours: 12},
            sources: [near, above],
        };

        expect(named(effective, "mode")).toBe("above");
        expect(named(effective, "apply")).toBe("near");
        expect(named(effective, "freshnessHours")).toBe("above");
    });

    it("does not let a policy for a few files decide about the whole instance", () => {
        const loop = {mode: "direct", loss: LOOP_DEFAULTS.loss} as const;
        const effective = {loop, sources: [source("file", loop, {path: "a.yml"}), source("application", loop)]};

        expect(named(effective, "mode")).toBe("file");
        expect(named(effective, "loss")).toBe("application");
    });

    it("puts mandatory exclusions after every other discovery rule", () => {
        const rules = (...list: readonly object[]): Schema<"LoopSettings"> =>
            ({discovery: {rules: list}}) as unknown as Schema<"LoopSettings">;

        const sources = [
            source("own", rules({pattern: "own"})),
            source("group", rules({pattern: "group", content: true})),
            source("root", rules({pattern: "keys", exclude: true}, {pattern: "root"}), {mandatory: true}),
        ];

        const {before, after} = layerRules(sources, "own");

        expect(before.map(({pattern}) => pattern)).toEqual(["root", "group"]);
        expect(after.map(({pattern}) => pattern)).toEqual(["keys"]);
    });
});

describe("a detection policy", () => {
    const RULE: RuleDraft = {
        id: "r",
        pattern: "config.yml",
        key: "session.salt",
        treatment: "secret",
        variable: "",
        reason: "Known to be one.",
    };

    const check = (changes: Partial<RuleDraft>): string | undefined =>
        checkDetection({intake: "inherit", rules: [{...RULE, ...changes}]})["r"];

    it("survives being read and written, and drops a variable that an exception cannot have", () => {
        const settings: Schema<"DetectionSettings"> = {
            intake: "protect",
            rules: [{pattern: "a.yml", key: ["x.y"], treatment: "secret", variable: "db.password", reason: "Yes."}],
        };

        const read = readDetection(settings);

        expect(writeDetection(read)).toEqual(settings);

        expect(writeDetection({...read, rules: read.rules.map(rule => ({...rule, treatment: "ordinary" as const}))})
            .rules?.[0]).not.toHaveProperty("variable");
    });

    it("checks names, keys, and reasons", () => {
        expect(check({})).toBeUndefined();
        expect(check({key: ""})).toBeUndefined();
        expect(check({variable: "Database"})).toContain("lowercase letters");
        expect(check({variable: "runtime.port"})).toContain("reserved");
        expect(check({reason: ""})).toBe("Say why the rule is needed.");
        expect(checkDetection({intake: "inherit", rules: []})["rules"]).toBeDefined();
    });

    it("knows exceptions, and the broad ones that a certain finding ignores", () => {
        expect(exemptsValues({rules: [RULE]})).toBe(false);
        expect(exemptsValues({rules: [{...RULE, treatment: "ordinary"}]})).toBe(true);
        expect(isBroad(RULE)).toBe(false);
        expect(isBroad({...RULE, pattern: "*.yml"})).toBe(true);
        expect(isBroad({...RULE, key: "**.salt"})).toBe(true);
    });
});

describe("an exception from a finding", () => {
    const subject = {applicationId: "north", environmentId: "production", path: "a.yml", key: ["salt"]};

    it("covers exactly one path, even one that looks like a pattern", () => {
        const path = "logs[1]/*what?.yml";

        expect(isPattern(quotePath(path))).toBe(true);
        expect(matchPath(quotePath(path), path)).toBe(true);
        expect(matchPath(quotePath(path), "logs1/xwhat!.yml")).toBe(false);
    });

    it("needs both permissions at the application", () => {
        expect(canExempt(subject, permission => permission === "policy.manage")).toBe(false);
        expect(canExempt(subject, permission => permission === "secret.declassify")).toBe(false);

        expect(canExempt(subject, (permission, place) => place?.scopeId === "north"
            && ["policy.manage", "secret.declassify"].includes(permission))).toBe(true);
    });

    it("keeps the rules and the obligation of the policy that it joins", () => {
        const rule = {pattern: "a.yml", treatment: "ordinary", reason: "Not one."} as const;
        const known = {pattern: "b.yml", treatment: "secret", reason: "One."} as const;

        const present = {
            mandatory: true,
            approvals: 0,
            separateAuthors: false,
            separatePublisher: false,
            detection: {intake: "refuse" as Schema<"DetectionIntake">, rules: [known]},
        };

        expect(amendSettings(present, rule)).toMatchObject({
            mandatory: true,
            detection: {intake: "refuse", rules: [known, rule]},
        });

        expect(amendSettings(undefined, rule)).toMatchObject({mandatory: false, detection: {rules: [rule]}});
    });
});
