import type {Schema} from "../../src/api/client";

import * as data from "./fixtures";
import {ago, uuid} from "./fixtures";

/** A workspace in which one group also includes what lives elsewhere. Every other fixture includes nothing. */

type Scope = Schema<"Scope">;

function find(slug: string): Scope {
    return data.scopes.find(({id}) => id === uuid(slug))!;
}

function refer({id, kind, name, path}: Scope): Schema<"ScopeReference"> {
    return {id, kind, name, path};
}

const root = find("root");
const games = find("games");
const survival = find("survival");
const arena = find("arena");

function scope(name: string, slug: string, kind: Scope["kind"], parent: Scope, includes = false): Scope {
    const path = parent.kind === "root" ? `/${slug}` : `${parent.path}/${slug}`;

    return {id: uuid(slug), parentId: parent.id, kind, slug, name, path, includes, createdAt: ago(60 * 24 * 9)};
}

export const winter = scope("Winter event", "winter", "group", root, true);
export const vacant = scope("Next season", "next-season", "group", root);

const lantern = scope("Lantern hunt", "lantern-hunt", "application", winter);

export const mixedScopes: Scope[] = [...data.scopes, winter, vacant, lantern];

/** What a group holds when it includes nothing. */
export function contents(scopes: readonly Scope[], id: string): Schema<"GroupContents"> {
    const inside = new Set([id]);

    // Homes come before what lives in them, so one pass finds everything beneath the group.
    scopes.forEach(item => inside.has(item.parentId ?? "") && inside.add(item.id));

    const homes = scopes.filter(item => item.kind === "application" && inside.has(item.id));

    return {
        group: refer(scopes.find(item => item.id === id) ?? root),
        version: 1,
        instances: data.instances.filter(item => homes.some(home => home.id === item.applicationId)).length,
        waiting: 0,
        homeApplications: homes.length,
        includedApplications: 0,
        included: false,
        incomplete: false,
    };
}

export const winterContents: Schema<"GroupContents"> = {
    group: refer(winter),
    version: 4,
    rule: {environmentIds: [uuid("events")], labels: {season: "winter"}},
    instances: 9,
    waiting: 2,
    homeApplications: 1,
    includedApplications: 4,
    included: true,
    incomplete: true,
};

const members: Schema<"GroupMember">[] = [
    {
        relation: "included",
        kind: "group",
        id: survival.id,
        name: survival.name,
        path: survival.path,
        home: refer(games),
        instances: 6,
        waiting: 0,
        expandable: true,
    },
    {
        relation: "included",
        kind: "application",
        id: arena.id,
        name: arena.name,
        path: arena.path,
        home: refer(games),
        environmentIds: [uuid("events")],
        instances: 2,
        waiting: 2,
        expandable: true,
    },
    {
        relation: "included",
        kind: "instance",
        id: uuid("instance/site/production/1"),
        name: "website-production-1",
        home: refer(find("website")),
        instances: 1,
        waiting: 0,
        expandable: false,
    },
];

function summarise(instance: Schema<"Instance">): Schema<"InstanceSummary"> {
    const {id: instanceId, name, applicationId, environmentId} = instance;

    return {instanceId, name, applicationId, environmentId};
}

const held = data.instances.filter(({applicationId}) =>
    [uuid("northreach"), uuid("southmere"), uuid("arena")].includes(applicationId)).map(summarise);

const instances: Schema<"GroupInstance">[] = [
    {
        instanceId: uuid("instance/lantern/events/1"),
        name: "lantern-hunt-events-1",
        applicationId: lantern.id,
        environmentId: uuid("events"),
        relation: "home",
        waiting: false,
    },
    ...held.map((item, index): Schema<"GroupInstance"> => ({
        ...item,
        relation: "included",
        waiting: index > held.length - 3,
    })),
];

/** The only instance of the group's own application. */
const own: Schema<"Instance"> = {
    ...data.instances[0]!,
    id: uuid("instance/lantern/events/1"),
    name: "lantern-hunt-events-1",
    applicationId: lantern.id,
    environmentId: uuid("events"),
};

export const provenance: Schema<"GroupProvenance"> = {
    reasons: [
        {scope: refer(survival), home: false, included: true, matched: false},
        {scope: refer(winter), home: false, included: false, matched: true},
    ],
    scopes: [refer(winter), refer(survival)],
    edges: [{parentId: winter.id, childId: survival.id, relation: "included"}],
    path: [refer(winter), refer(survival), refer(find("northreach"))],
    incomplete: false,
};

const jonas: Schema<"Subject"> = {kind: "user", id: uuid("jonas"), name: "Jonas Lindqvist"};
const aroha: Schema<"Subject"> = {kind: "user", id: uuid("aroha"), name: "Aroha Ngata"};

const joined: Schema<"GrantDifference"> = {
    grantId: uuid("grant/winter/jonas"),
    scope: refer(winter),
    subject: jonas,
    role: "operator",
    included: "approval",
    whole: 0,
    approved: 0,
    waiting: 2,
    ending: 0,
};

export const included: Schema<"GroupPreview"> = {
    groups: [{group: refer(winter), joining: held.slice(0, 2), leaving: []}],
    grants: [joined, {...joined, grantId: uuid("grant/winter/aroha"), subject: aroha, waiting: 0, approved: 2}],
    hiddenGrants: 1,
    incomplete: false,
};

export const moved: Schema<"GroupPreview"> = {
    groups: [
        {group: refer(winter), joining: held.slice(0, 4), leaving: []},
        {group: refer(games), joining: [], leaving: held.slice(0, 4)},
    ],
    grants: [
        {...joined, waiting: 0, whole: 4},
        {...joined, grantId: uuid("grant/games/aroha"), scope: refer(games), subject: aroha, waiting: 0, ending: 4},
    ],
    hiddenGrants: 0,
    incomplete: false,
};

const winterGrants: Schema<"Grant">[] = [
    {
        id: uuid("grant/winter/jonas"),
        subject: jonas,
        role: "operator",
        scopeId: winter.id,
        included: "approval",
        approved: 6,
        waiting: 2,
        createdAt: ago(60 * 24 * 8),
    },
    {
        id: uuid("grant/winter/aroha"),
        subject: aroha,
        role: "viewer",
        scopeId: winter.id,
        included: "none",
        approved: 0,
        waiting: 0,
        createdAt: ago(60 * 24 * 2),
    },
];

const requests: Schema<"InstanceAccessRequest">[] = [
    {
        id: uuid("request/arena"),
        grant: winterGrants[0]!,
        state: "waiting",
        count: 2,
        applications: [{
            applicationId: arena.id,
            name: arena.name,
            path: arena.path,
            environmentIds: [uuid("events")],
        }],
        instances: [],
        requestedAt: ago(35),
    },
    {
        id: uuid("request/site"),
        grant: {...winterGrants[0]!, subject: aroha, role: "viewer", included: "approval"},
        state: "waiting",
        count: 1,
        applications: [],
        instances: [{
            instanceId: uuid("instance/site/production/1"),
            name: "website-production-1",
            applicationId: uuid("website"),
            environmentId: uuid("production"),
        }],
        requestedAt: ago(60 * 5),
    },
];

const single: Schema<"InstanceGrant">[] = [{
    id: uuid("instance-grant"),
    instance: held[0]!,
    subject: aroha,
    role: "operator",
    createdAt: ago(60 * 24),
}];

/** Answers for a group with included members, keyed as `serve` expects overrides. */
export const MIXED: Readonly<Record<string, unknown>> = {
    scopes: {items: mixedScopes},
    instances: (address: URL) => ({
        items: [...data.instances, own].filter(item => (["applicationId", "environmentId", "agentId"] as const)
            .every(key => [null, item[key]].includes(address.searchParams.get(key)))),
    }),
    [`scopes/${winter.id}/contents`]: winterContents,
    [`scopes/${winter.id}/members`]: {items: members, incomplete: true},
    [`scopes/${winter.id}/instances`]: {items: instances, incomplete: true},
    [`scopes/${winter.id}/instances/${held[0]!.instanceId}`]: provenance,
    [`scopes/${winter.id}/contents/preview`]: included,
    [`scopes/${vacant.id}/contents`]: {...contents(mixedScopes, vacant.id)},
    [`scopes/${arena.id}/groups`]: {
        items: [
            {group: refer(winter), matched: false, environmentIds: [uuid("events")]},
            {group: refer(vacant), matched: true},
        ],
        incomplete: false,
    },
    [`scopes/${arena.id}/move/access`]: moved,
    grants: {items: [...data.grants, ...winterGrants]},
    "instance-access-requests": {items: requests},
    "instance-grants": {items: single},
};

const counts: Schema<"BulkCounts"> = {
    total: 60, pending: 0, running: 0, succeeded: 60, failed: 0, refused: 0, skipped: 0, cancelled: 0,
};

function bulk(name: string, change: Partial<Schema<"BulkOperation">>): Schema<"BulkOperation"> {
    return {
        id: uuid(`bulk/${name}`),
        action: "restart",
        state: "finished",
        selection: {names: [winter.name], instances: 0},
        batchSize: 25,
        parallel: 5,
        failureLimit: 3,
        counts,
        incomplete: false,
        author: {kind: "user", id: uuid("mira"), name: "Mira Okafor"},
        createdAt: ago(60 * 3),
        finishedAt: ago(60 * 2),
        ...change,
    };
}

export const pausedBulk = bulk("paused", {
    state: "paused",
    code: "failure_limit",
    counts: {...counts, pending: 35, succeeded: 20, failed: 4, refused: 1},
    incomplete: true,
    createdAt: ago(4),
});

export const bulkOperations: Schema<"BulkOperation">[] = [
    bulk("running", {
        action: "start",
        state: "running",
        selection: {names: [], instances: 12},
        counts: {...counts, total: 12, pending: 4, running: 3, succeeded: 5},
        createdAt: ago(1),
    }),
    pausedBulk,
    bulk("partial", {counts: {...counts, succeeded: 58, failed: 2}}),
    bulk("stopped", {
        action: "stop",
        state: "cancelled",
        selection: {names: [], instances: 0, filter: {search: "staging"}},
        counts: {...counts, succeeded: 40, cancelled: 20},
        createdAt: ago(60 * 30),
    }),
    bulk("complete", {selection: {names: [games.name, "Web"], instances: 0}, createdAt: ago(60 * 24 * 3)}),
];

const RESULTS: readonly Schema<"BulkResultState">[] = ["failed", "failed", "refused", "running", "pending"];

export const bulkResults: Schema<"BulkResult">[] = data.instances.slice(0, 12).map((instance, index) => {
    const state = RESULTS[index] ?? "succeeded";

    return {
        ...summarise(instance),
        state,
        reasons: [winter.name],
        ...(state === "refused" || state === "pending" ? {} : {operationId: uuid(`operation/bulk/${index}`)}),
        ...(state === "failed"
            ? {error: {code: "stop_timeout", message: "The instance did not stop within 60 seconds."}}
            : {}),
        ...(state === "refused"
            ? {error: {code: "forbidden", message: "You may no longer control this instance."}}
            : {}),
    };
});

const targets = data.instances.map(summarise).map((item, index) => ({...item, refused: index === 3}));

const shares = data.scopes.map(({id, name}) => ({
    applicationId: id,
    name,
    count: targets.filter(item => item.applicationId === id).length,
})).filter(({count}) => count > 0);

export const bulkPreview: Schema<"BulkPreview"> = {
    digest: "d1",
    total: targets.length,
    refused: 1,
    incomplete: false,
    applications: shares,
    items: targets,
};

const proposal = data.moveProposal;

export const groupProposal: Schema<"Proposal"> = {
    ...proposal,
    change: {
        action: "group.update",
        resourceId: winter.id,
        group: {
            version: 4,
            includeScopes: [{scopeId: arena.id, environmentIds: [uuid("events")]}],
            removeInstanceIds: [uuid("instance/site/production/1")],
            rule: {environmentIds: [uuid("events")], labels: {season: "winter"}},
        },
    },
};
