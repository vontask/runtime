// @vitest-environment node
import {describe, expect, it} from "vitest";

import type {Schema} from "@/api/client";
import {assessAgent, assessDeployment, assessInstance} from "@/features/fleet/condition";
import {describeHook} from "@/features/fleet/event-list";
import {collectConcerns} from "@/features/overview/concerns";

import {instance} from "./build";

const agent = {id: "a1", name: "syd-01", state: "online", cordoned: false, providers: []} as unknown as Schema<"Agent">;

const nothing = {
    instances: [],
    agents: [],
    demands: [],
    deployments: [],
    names: new Map<string, string>(),
    suspended: [],
};

function deployment(id: string, state: string): Schema<"Deployment"> {
    return {
        id,
        state,
        applicationId: "north",
        environmentId: "production",
        cancelling: false,
        progress: {total: 4, succeeded: 3, failed: 1},
    } as unknown as Schema<"Deployment">;
}

describe("assessInstance", () => {
    it.each([
        [instance(), "settled", "Ready"],
        [instance({observed: {ready: false}}), "warning", "Running, not ready"],
        [instance({observed: {ready: false}, operationId: "o"}), "moving", "Waiting for readiness"],
        [instance({observed: {releaseId: "old"}}), "warning", "On another release"],
        [instance({observed: {releaseId: "old"}, operationId: "o"}), "moving", "Changing release"],
        [instance({observed: {drifted: ["a.yaml"]}}), "warning", "Files edited on the machine"],
        [instance({observed: {state: "stopped"}}), "warning", "Stopped, should be running"],
        [instance({desired: {running: false}, observed: {state: "stopped"}}), "idle", "Stopped"],
        [instance({desired: {running: false}}), "warning", "Running, should be stopped"],
        [instance({observed: {state: "failed"}}), "failed", "Failed"],
        [instance({observed: {state: "unknown"}}), "unknown", "No recent report"],
        [instance({desired: {removed: true}, observed: {state: "failed"}}), "moving", "Removing"],
        [instance({holds: [{
            id: "h1", reason: "maintenance", state: "active",
            author: {kind: "user", name: "Mira"}, createdAt: "2026-11-30T00:00:00Z",
        }]}), "warning", "On hold"],
    ])("case %#: %3$s", (subject, tone, label) => {
        expect(assessInstance(subject)).toEqual({tone, label});
    });
});

it("does not call a silent agent failed, or a finished rollout cancelling", () => {
    expect(assessAgent({...agent, state: "offline"})).toEqual({tone: "unknown", label: "Not reporting"});
    expect(assessDeployment({state: "succeeded", cancelling: true}).label).toBe("Deployed");
    expect(assessDeployment({kind: "restart", state: "succeeded", cancelling: false}).label).toBe("Restarted");
});

it("describes a finished hook and stays quiet while one runs", () => {
    const hook = {
        phase: "drain", kind: "http", state: "failed", code: "hook_timed_out", try: 2, milliseconds: 1500,
    } as const;

    expect(describeHook(hook)).toBe("Failed after 1.5 s because it took too long (HTTP request, run 2)");
    expect(describeHook({...hook, state: "started"})).toBeUndefined();
});

describe("collectConcerns", () => {
    it("is empty when everything is as wanted", () => {
        expect(collectConcerns({...nothing, instances: [instance()], agents: [agent]})).toEqual([]);
    });

    it("reports a silent agent once instead of every instance on it", () => {
        const lost = ["i1", "i2"].map(id => instance({id, observed: {state: "unknown"}}));
        const concerns = collectConcerns({...nothing, instances: lost, agents: [{...agent, state: "offline"}]});

        expect(concerns.map(({key, detail}) => [key, detail])).toEqual([
            ["agent/a1", "2 instances assigned to it may still be running."],
        ]);
    });

    it("keeps an unknown instance whose agent does report", () => {
        expect(collectConcerns({
            ...nothing,
            instances: [instance({observed: {state: "unknown"}})],
            agents: [agent],
        })).toHaveLength(1);
    });

    it("groups the same problem and puts failures first", () => {
        const concerns = collectConcerns({
            ...nothing,
            instances: [
                instance({id: "1", name: "n-1", observed: {drifted: ["a"]}}),
                instance({id: "2", name: "n-2", observed: {state: "failed"}}),
                instance({id: "3", name: "n-3", observed: {state: "failed"}}),
            ],
        });

        expect(concerns.map(({title}) => title)).toEqual([
            "2 instances: Failed",
            "n-1: Files edited on the machine",
        ]);
    });

    it("forgets a failed deployment once a later one succeeds", () => {
        const failed = deployment("d1", "failed");

        expect(collectConcerns({...nothing, deployments: [deployment("d2", "succeeded"), failed]})).toEqual([]);

        expect(collectConcerns({...nothing, deployments: [failed]})[0]?.title)
            .toBe("Last deployment failed on 1 of 4 instances");
    });
});
