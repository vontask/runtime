// @vitest-environment node
import {describe, expect, it} from "vitest";

import {listReceivers} from "@/features/fleet/takeover-dialog";
import {
    compareDefinitions,
    parseDefinition,
    readPin,
    readViolations,
    removePin,
    STARTER,
} from "@/features/templates/template-definition";
import {
    checkValue,
    describeRules,
    needsValue,
    writeValues,
    type Variable,
} from "@/features/templates/variable-values";

import {instance} from "./build";

function variable(details: Partial<Variable>): Variable {
    return {name: "value", type: "text", ...details};
}

describe("variables", () => {
    it.each<readonly [Partial<Variable>, readonly string[], readonly string[]]>([
        [{type: "integer", minimum: 1, maximum: 10}, ["1", "+7", "10", ""], ["0", "11", "2.5", "1e1", "ten"]],
        [{type: "integer"}, ["9223372036854775807", "-9223372036854775808"], ["9223372036854775808"]],
        [{type: "number", minimum: 0}, ["0.5", ".5", "2e3"], ["-1", "NaN", "Infinity", "0x1f", "1,5"]],
        [{type: "boolean"}, ["true", "0"], ["yes", "TRUE"]],
        [{type: "choice", choices: ["easy", "hard"]}, ["easy"], ["Easy", "normal"]],
        [{type: "text", minLength: 2, maxLength: 3}, ["ab", "🎉🎉"], ["a", "abcd"]],
        [{type: "text", pattern: "^[a-z]+$"}, ["abc"], ["ABC"]],
        [{type: "secret"}, [], ["hunter2"]],
    ])("applies the rules of %j", (details, accepted, refused) => {
        expect(accepted.filter(text => checkValue(variable(details), text) !== undefined)).toEqual([]);
        expect(refused.filter(text => checkValue(variable(details), text) === undefined)).toEqual([]);
    });

    it("leaves a pattern that only the server understands to the server", () => {
        expect(checkValue(variable({pattern: "(?i)^a$"}), "b")).toBeUndefined();
    });

    it("asks only for a required variable without a default", () => {
        expect(needsValue(variable({required: true}))).toBe(true);
        expect(needsValue(variable({required: true, default: "x"}))).toBe(false);
        expect(needsValue(variable({}))).toBe(false);
    });

    it("describes the rules in a sentence", () => {
        expect(describeRules(variable({type: "integer", minimum: 1, maximum: 9}))).toBe("A whole number, from 1 to 9.");
        expect(describeRules(variable({type: "choice", choices: ["a", "b"]}))).toBe("One of a, b.");
        expect(describeRules(variable({}))).toBe("");
    });

    it("writes what was entered, and a secret only as a reference", () => {
        const variables = [
            variable({name: "motd"}),
            variable({name: "slots", type: "integer", default: "20"}),
            variable({name: "token", type: "secret", required: true}),
            variable({name: "owner", title: "Owner", required: true}),
        ];

        expect(writeValues(variables, {
            motd: {text: "Hi", secretId: ""},
            slots: {text: "many", secretId: ""},
            token: {text: "", secretId: "s1"},
        })).toEqual({
            values: [
                {name: "motd", source: {literal: "Hi"}},
                {name: "slots", source: {literal: "many"}},
                {name: "token", source: {secret: {id: "s1"}}},
            ],
            problems: {slots: "Enter a whole number."},
            missing: ["Owner"],
        });
    });
});

describe("definitions", () => {
    it("reads its own starting point", () => {
        expect(parseDefinition(JSON.stringify(STARTER))).toEqual(STARTER);
    });

    it.each(["", "[]", "{\"file\": []}", "{\"workload\": []}", "{\"files\": {}}", "{\"variables\": [1]}"])(
        "refuses %j",
        text => expect(parseDefinition(text)).toBeTypeOf("string"),
    );

    it("says what another version asks of an application", () => {
        const before = {workload: {install: {script: "a"}}, variables: [variable({name: "old"}), variable({})]};
        const after = {workload: {install: {script: "b"}}, variables: [variable({}), variable({name: "new"})]};

        expect(compareDefinitions(before, after)).toMatchObject({
            added: [{name: "new"}], removed: [{name: "old"}], installs: true, upgrades: false,
        });

        expect(compareDefinitions(before, {...before, workload: {...before.workload, upgrade: {script: "c"}}}))
            .toMatchObject({added: [], removed: [], installs: false, upgrades: true});
    });

    it("reads a pin only when it is complete", () => {
        expect(readPin({template: {id: "t", version: 2}})).toEqual({id: "t", version: 2});
        expect(readPin({template: {id: "t"}})).toBeUndefined();
        expect(readPin({template: null})).toBeUndefined();
    });

    it("removes a pin without dropping the rest of a workload layer", () => {
        expect(removePin({template: {id: "t", version: 2}, command: ["run"], limits: {cpuMillis: 250}}))
            .toEqual({template: null, command: ["run"], limits: {cpuMillis: 250}});

        expect(removePin(undefined)).toEqual({template: null});
    });

    it("reads violations without trusting their shape", () => {
        expect(readViolations({violations: [{path: "workload.image", message: "Missing."}, 3, {path: 1}]}))
            .toEqual([{path: "workload.image", message: "Missing."}, {path: "", message: ""}]);

        expect(readViolations({})).toEqual([]);
    });
});

it("offers a volume only to instances on its machine, and stopped ones of the same application first", () => {
    const kept = {agentId: "a1", applicationId: "north"};

    const instances = [
        instance({id: "running"}),
        instance({id: "stopped", desired: {running: false}}),
        instance({id: "other", applicationId: "web", desired: {running: false}}),
        instance({id: "elsewhere", agentId: "a2", desired: {running: false}}),
        instance({id: "removed", desired: {running: false, removed: true}}),
        instance({id: "managed", observed: {state: "managed"}}),
        instance({id: "forbidden", applicationId: "arena", desired: {running: false}}),
    ];

    const found = listReceivers(instances, kept, (_, place) => place?.scopeId !== "arena");

    expect(found.map(({id}) => id)).toEqual(["stopped", "running", "other"]);
});
