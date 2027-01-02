import {describe, expect, it} from "vitest";

import type {Schema} from "@/api/client";
import {findMachines, listLabels} from "@/features/fleet/create-machines";

function machine(name: string, update: Partial<Schema<"Agent">> = {}): Schema<"Agent"> {
    return {
        id: name,
        name,
        state: "online",
        cordoned: false,
        labels: {region: "syd"},
        providers: [{name: "docker", available: true, capabilities: []}],
        capacity: {},
        createdAt: "2026-11-30T00:00:00Z",
        ...update,
    };
}

const machines = [
    machine("syd-01"),
    machine("syd-02", {cordoned: true}),
    machine("syd-03", {providers: [{name: "docker", available: false, capabilities: []}]}),
    machine("mel-01", {state: "offline", labels: {region: "mel"}}),
    machine("per-01", {labels: {region: "per", gpu: "yes"}}),
    machine("old-01", {state: "revoked", labels: {region: "old"}}),
];

describe("findMachines", () => {
    it("leaves out machines that cannot take an instance now", () => {
        expect(findMachines(machines, "docker", {}).map(({name}) => name)).toEqual(["syd-01", "per-01"]);
    });

    it("requires every label and the provider", () => {
        expect(findMachines(machines, "docker", {region: "per", gpu: "yes"}).map(({name}) => name)).toEqual(["per-01"]);
        expect(findMachines(machines, "docker", {region: "syd", gpu: "yes"})).toEqual([]);
        expect(findMachines(machines, "files", {})).toEqual([]);
    });
});

it("lists each label of the machines in use once", () => {
    expect(listLabels(machines)).toEqual(["gpu=yes", "region=mel", "region=per", "region=syd"]);
});
