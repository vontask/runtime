// @vitest-environment node
import {describe, expect, it} from "vitest";

import {ApiError, type Schema} from "@/api/client";
import {resolveResources} from "@/api/feed";
import {comparePatches} from "@/features/configuration/patch-diff";
import type {Operation} from "@/features/configuration/patch-path";
import {describeChange, readDemand, type Directory} from "@/features/governance/change-text";
import {assessProposal} from "@/features/governance/condition";
import {describeSettings, nameReviewers, readRequirements} from "@/features/governance/policy-text";
import {needsApproval, readTickets} from "@/features/governance/propose-dialog";
import {awaitsAnother, findBarrier, findLapses, hasMoved, listApprovers} from "@/features/governance/standing";

const RULE: Schema<"Requirement"> = {
    policyId: "p1",
    version: 1,
    kind: "publication",
    scopeId: "root",
    mandatory: false,
    approvals: 2,
    received: 0,
    separateAuthors: true,
    separatePublisher: false,
    met: false,
};

function readiness(...rules: readonly Partial<Schema<"Requirement">>[]): Schema<"ApprovalReadiness"> {
    return {
        ready: false,
        content: "c1",
        impact: "i1",
        authors: ["jonas"],
        requirements: rules.map(rule => ({...RULE, ...rule})),
        blockers: [],
    };
}

function approve(personId: string, content = "c1", impact = "i1"): Schema<"Decision"> {
    return {
        id: `${personId}/${content}/${impact}`,
        action: "approved",
        actor: {kind: "user", id: personId, name: personId},
        personId,
        content,
        impact,
        requirements: [],
        at: "2026-11-30T04:20:00Z",
    };
}

describe("approvals", () => {
    it("lapse when the content or the outcome becomes different, and say which", () => {
        const decisions = [approve("mira"), approve("jonas", "c0"), approve("aroha", "c1", "i0")];

        expect([...listApprovers(decisions, readiness({}))]).toEqual(["mira"]);

        expect([...findLapses(decisions, readiness({})).entries()]).toEqual([
            ["jonas/c0/i1", "content"],
            ["aroha/c1/i0", "impact"],
        ]);
    });

    it("are not called lapsed while the present state cannot be calculated", () => {
        const blocked = {...readiness({}), blockers: [{code: "conflict", message: "Conflict."}]};

        delete blocked.content;
        delete blocked.impact;

        expect(findLapses([approve("mira", "c0")], blocked).size).toBe(0);

        expect(findBarrier(blocked, [], {person: "mira", authors: new Set(), permitted: true}))
            .toEqual({kind: "blocked"});
    });

    it("wait for another person when the publisher may not be an approver", () => {
        expect(awaitsAnother(readiness({received: 2, separatePublisher: true}))).toBe(true);
        expect(awaitsAnother(readiness({received: 2}, {received: 1}))).toBe(false);
        expect(awaitsAnother(readiness())).toBe(false);
    });

    it("ask for another look when the page changed under the reader", () => {
        expect(hasMoved({content: "c1", impact: "i0"}, readiness({}))).toBe(true);
        expect(hasMoved({content: "c1", impact: "i1"}, readiness({}))).toBe(false);
    });
});

describe("findBarrier", () => {
    const mira = {person: "mira", authors: new Set<string>(), permitted: true};
    const author = {...mira, authors: new Set(["mira"])};

    it("explains why the reader cannot approve", () => {
        expect(findBarrier(readiness({}), [], {...mira, permitted: false})).toEqual({kind: "permission"});
        expect(findBarrier(readiness({}), [], author)).toEqual({kind: "author"});
        expect(findBarrier(readiness({}), [approve("mira")], mira)).toEqual({kind: "approved"});
        expect(findBarrier(readiness({reviewers: ["jonas"]}), [], mira)).toEqual({kind: "reviewers"});
        expect(findBarrier(readiness(), [], mira)).toEqual({kind: "unneeded"});
    });

    it("stays silent when an approval may count for at least one policy", () => {
        expect(findBarrier(readiness({}), [], mira)).toBeUndefined();
        expect(findBarrier(readiness({}, {separateAuthors: false}), [], author)).toBeUndefined();
        expect(findBarrier(readiness({reviewers: ["jonas"]}, {}), [], mira)).toBeUndefined();
        expect(findBarrier(readiness({}), [approve("mira", "c0")], mira)).toBeUndefined();
    });
});

it("never calls a listed proposal ready, because a listing cannot know", () => {
    expect(assessProposal({kind: "publication", state: "open"}).label).toBe("Open");

    expect(assessProposal({kind: "publication", state: "open", readiness: {...readiness(), ready: true}}).label)
        .toBe("Ready to publish");
});

it("names reviewers it can see and counts the others", () => {
    const names = new Map([["mira", "Mira"], ["jonas", "Jonas"]]);

    expect(nameReviewers(undefined, names)).toBe("anyone who may review here");
    expect(nameReviewers(["mira", "jonas"], names)).toBe("Mira or Jonas");
    expect(nameReviewers(["mira", "gone"], names)).toBe("Mira or one other person");
    expect(nameReviewers(["gone", "away"], names)).toBe("2 named people");
    expect(describeSettings({...RULE, approvals: 0}, "publication", names)).toBe("No approval needed.");
});

describe("administrative changes", () => {
    const hidden: Directory = {
        nameScope: () => undefined,
        nameContainer: () => undefined,
        nameSubject: () => undefined,
        findUsed: () => undefined,
        findPolicy: () => undefined,
        findGrant: () => undefined,
        findRole: () => undefined,
    };

    const grant = {subjectKind: "user", subjectId: "u1", role: "viewer", scopeId: "games"} as const;

    it("stay readable when what they name is hidden or gone", () => {
        expect(describeChange({action: "grant.create", grant}, hidden))
            .toBe("Give a person the viewer role on a place you cannot see");

        expect(describeChange({action: "grant.delete", resourceId: "g1"}, hidden)).toBe("Remove someone's access");
        expect(describeChange({action: "role.update", resourceId: "r1"}, hidden)).toBe("Change a custom role");

        expect(describeChange({action: "grant.create", grant: {...grant, role: "custom", roleId: "r1"}}, hidden))
            .toBe("Give a person the custom role on a place you cannot see");

        expect(describeChange({action: "retention.update", retention: {}}, hidden)).toBe("Keep audit records for good");

        expect(describeChange({action: "content_retention.update"}, hidden))
            .toBe("Change which releases and revisions keep their assets");
    });

    it("ask for the permission that applying them takes", () => {
        expect(readDemand({action: "content_retention.update"}, hidden))
            .toEqual({permission: "policy.manage", place: {}});

        expect(readDemand({action: "grant.create", grant}, hidden))
            .toEqual({permission: "access.manage", place: {scopeId: "games"}});

        expect(readDemand({action: "policy.delete", resourceId: "p1"}, hidden))
            .toEqual({permission: "policy.manage", place: undefined});
    });

    it("name an archived scope by its path, and ask for access at what is still in use", () => {
        const known: Directory = {...hidden, nameScope: () => "games/arena", findUsed: () => "games"};

        expect(describeChange({action: "scope.archive", resourceId: "arena"}, hidden))
            .toBe("Archive a place you cannot see");

        expect(describeChange({action: "scope.restore", resourceId: "arena"}, known)).toBe("Restore games/arena");

        expect(describeChange({action: "scope.delete", resourceId: "arena", confirmation: "games/arena"}, hidden))
            .toBe("Delete games/arena for good");

        expect(readDemand({action: "scope.archive", resourceId: "arena"}, known))
            .toEqual({permission: "scope.manage", place: {scopeId: "arena"}});

        expect(readDemand({action: "scope.delete", resourceId: "arena"}, known))
            .toEqual({permission: "scope.manage", place: {scopeId: "games"}});

        expect(readDemand({action: "scope.restore", resourceId: "arena"}, hidden))
            .toEqual({permission: "scope.manage", place: undefined});
    });

    it("name a quota change by its resource and scope", () => {
        const quotaSubject = {resource: "backup_bytes", unit: "bytes", scopeId: "games", scopePath: "games"} as const;

        expect(describeChange({action: "quota.update", resourceId: "q1", quotaSubject}, hidden))
            .toBe("Change the backup storage quota on games");

        expect(describeChange({action: "quota.create", quota: {scopeId: "s1", resource: "groups", limit: 4}}, hidden))
            .toBe("Add the groups quota on a place you cannot see");

        expect(describeChange({action: "quota.delete", resourceId: "q1"}, hidden))
            .toBe("Delete a quota on a place you cannot see");

        expect(readDemand({action: "quota.delete", resourceId: "q1", quotaSubject}, hidden))
            .toEqual({permission: "policy.manage", place: {scopeId: "games"}});
    });

    it("name what a group and a grant do with included instances", () => {
        const known: Directory = {
            ...hidden,
            nameScope: () => "Games / Event",
            findGrant: () => ({
                id: "g1",
                subject: {kind: "user", id: "u1", name: "Mira"},
                role: "operator",
                scopeId: "event",
                included: "none",
                approved: 0,
                waiting: 0,
                createdAt: "",
            }),
        };

        expect(describeChange({action: "group.update", resourceId: "event"}, known))
            .toBe("Change what Games / Event includes");

        expect(describeChange({action: "grant.update", resourceId: "g1"}, known))
            .toBe("Change how Mira's operator access on Games / Event treats included instances");

        expect(readDemand({action: "group.update", resourceId: "event"}, known))
            .toEqual({permission: "group.manage", place: {scopeId: "event"}});
    });

    it("become a proposal only when approval is what is missing", () => {
        const refusal = new ApiError("approval_required", "Needs approval.", 409, {requirements: [RULE]});

        expect(needsApproval(refusal)).toBe(true);
        expect(readRequirements(refusal)).toEqual([RULE]);
        expect(needsApproval(new ApiError("forbidden", "Not allowed.", 403))).toBe(false);
        expect(readRequirements(new ApiError("approval_required", "Needs approval.", 409))).toEqual([]);
    });
});

it("reads one ticket from each line", () => {
    expect(readTickets(" OPS-1 \n\nOPS-2\nOPS-1\n")).toEqual(["OPS-1", "OPS-2"]);
});

it("compares patches by path, including repeated operations", () => {
    const limit: Operation = {op: "set", path: ["server", "limit"], value: 1};
    const world: Operation = {op: "append", path: ["worlds"], value: "a"};
    const steps = comparePatches([limit, world], [{...limit, value: 2}, world, {...world, value: "b"}]);

    expect(steps.map(({before, after}) => [before?.op, after?.op])).toEqual([["set", "set"], [undefined, "append"]]);
    expect(comparePatches([limit], [limit])).toEqual([]);
});

it("refreshes proposals when what they would do may have changed", () => {
    expect(resolveResources("revision.published")).toContain("proposal");
    expect(resolveResources("policy.updated")).toEqual(expect.arrayContaining(["policy", "proposal"]));
    expect(resolveResources("deployment.approved")).toContain("deployment");
});
