import type {Schema} from "../../src/api/client";
import {uuid} from "./fixtures";

function scope(name: string, kind: Schema<"ScopeKind">, path: string): Schema<"ScopeReference"> {
    return {id: uuid(name), kind, name, path};
}

const games = scope("games", "group", "/games");
const bots = scope("bots", "group", "/bots");
const north = scope("northreach", "application", "/games/survival/northreach");
const web = scope("web", "group", "/web");
const root = scope("root", "root", "/");

const jonas: Schema<"Subject"> = {kind: "user", id: uuid("jonas"), name: "Jonas Lindqvist"};
const aroha: Schema<"Subject"> = {kind: "user", id: uuid("aroha"), name: "Aroha Ngata"};
const pipeline: Schema<"Subject"> = {kind: "token", id: uuid("pipeline"), name: "Release pipeline"};

const targetNorth: Schema<"AccessTarget"> = {
    kind: "instance",
    id: uuid("instance/north/production/1"),
    name: "northreach-production-1",
    applicationId: uuid("northreach"),
    environmentId: uuid("production"),
};

export const accessOverview: Schema<"AccessOverviewPage"> = {
    incomplete: false,
    summary: {
        peopleWithoutAccess: 1,
        unusedRoles: [
            {role: "viewer", name: "viewer"},
            {role: "custom", roleId: uuid("role"), name: "Release manager"},
        ],
        futureMemberGrants: 2,
        waitingRequests: 1,
        incomplete: false,
    },
    items: [
        {
            subject: jonas,
            target: {kind: "scope", id: games.id, name: "Game servers", path: "/games", scopeKind: "group"},
            permissions: [
                "config.read", "release.read", "instance.read", "operation.read", "agent.read", "secret.read",
                "config.write", "config.publish", "release.create", "proposal.review", "config.enforce",
                "deployment.create", "target.write", "instance.control", "secret.write", "console.read",
                "console.write", "file.read", "file.write", "backup.read", "backup.create", "backup.restore",
                "backup.delete", "schedule.manage", "group.manage",
            ],
            reasons: [
                {
                    grantId: uuid("grant/jonas/operator/games"),
                    role: "operator",
                    origin: "direct",
                    state: "approved",
                    effect: "effective",
                    permissions: [
                        "config.read", "release.read", "instance.read", "operation.read", "agent.read", "secret.read",
                        "config.write", "config.publish", "release.create", "proposal.review", "config.enforce",
                        "deployment.create", "target.write", "instance.control", "secret.write", "console.read",
                        "console.write", "file.read", "file.write", "backup.read", "backup.create", "backup.restore",
                        "backup.delete", "schedule.manage", "group.manage",
                    ],
                    scope: games,
                    included: "approval",
                    home: false,
                },
            ],
        },
        {
            subject: jonas,
            target: targetNorth,
            permissions: [
                "instance.read", "instance.control", "console.read", "console.write", "file.read", "file.write",
            ],
            reasons: [
                {
                    grantId: uuid("grant/jonas/operator/games"),
                    role: "operator",
                    origin: "direct",
                    state: "approved",
                    effect: "effective",
                    permissions: [
                        "instance.read", "instance.control", "console.read", "console.write", "file.read", "file.write",
                    ],
                    scope: games,
                    included: "approval",
                    home: true,
                    membership: [{
                        scope: north,
                        cause: "home",
                        path: [games, north],
                    }],
                },
                {
                    grantId: uuid("grant/jonas/viewer/root"),
                    role: "viewer",
                    roleName: "Release manager",
                    roleId: uuid("role"),
                    origin: "mapped",
                    mappingId: uuid("mapping/engineering"),
                    state: "approved",
                    effect: "effective",
                    permissions: ["config.read", "instance.read"],
                    scope: root,
                    included: "none",
                    home: true,
                    membership: [{
                        scope: north,
                        cause: "home",
                        path: [root, games, north],
                    }],
                },
                {
                    grantId: uuid("grant/jonas/viewer/bots"),
                    role: "viewer",
                    origin: "direct",
                    state: "waiting",
                    effect: "waiting",
                    permissions: ["instance.read"],
                    scope: bots,
                    included: "approval",
                    home: false,
                    membership: [{
                        scope: north,
                        cause: "included",
                        path: [bots, north],
                    }],
                },
            ],
        },
        {
            subject: pipeline,
            target: {kind: "scope", id: web.id, name: "Web", path: "/web", scopeKind: "group"},
            permissions: ["config.read", "release.read", "instance.read", "deployment.create", "target.write"],
            reasons: [
                {
                    grantId: uuid("grant/pipeline/operator/web"),
                    role: "operator",
                    origin: "direct",
                    state: "approved",
                    effect: "effective",
                    permissions: [
                        "config.read", "release.read", "instance.read", "operation.read", "agent.read", "secret.read",
                        "deployment.create", "target.write", "instance.control", "console.read", "console.write",
                        "file.read", "file.write", "backup.read", "backup.create", "backup.restore", "schedule.manage",
                    ],
                    scope: web,
                    included: "none",
                    home: false,
                },
            ],
        },
        {
            subject: aroha,
            target: targetNorth,
            permissions: [],
            reasons: [
                {
                    grantId: uuid("grant/aroha/viewer/games"),
                    role: "viewer",
                    origin: "direct",
                    state: "waiting",
                    effect: "waiting",
                    permissions: ["instance.read"],
                    scope: games,
                    included: "approval",
                    home: false,
                    membership: [{
                        scope: north,
                        cause: "included",
                        path: [games, north],
                    }],
                },
            ],
        },
    ],
};

export const accessSummary: Schema<"AccessSummary"> = accessOverview.summary!;

export const accessSelf: Schema<"AccessOverviewPage"> = {
    incomplete: false,
    items: [{
        subject: {kind: "user", id: uuid("mira"), name: "Mira Okafor"},
        target: {kind: "scope", id: root.id, name: "Tidewater", path: "/", scopeKind: "root"},
        permissions: [
            "config.read", "release.read", "instance.read", "operation.read", "agent.read", "secret.read",
            "config.write", "config.publish", "access.manage", "token.manage", "workspace.manage", "audit.read",
            "policy.manage", "scope.manage",
        ],
        reasons: [{
            grantId: uuid("grant/mira/admin/root"),
            role: "admin",
            origin: "direct",
            state: "approved",
            effect: "effective",
            permissions: [
                "config.read", "release.read", "instance.read", "operation.read", "agent.read", "secret.read",
                "config.write", "config.publish", "access.manage", "token.manage", "workspace.manage", "audit.read",
                "policy.manage", "scope.manage",
            ],
            scope: root,
            included: "none",
            home: false,
        }],
    }],
};

export const accessBulkPreview: Schema<"AccessBulkPreview"> = {
    digest: "8c1f4a2b7d9e3a6f0b5c8d1e4f7a2b9c6d3e0f5a8b1c4d7e2f9a6b3c0d5e8f1a",
    approvalsRequired: false,
    changes: {add: 3, update: 0, remove: 0},
    people: [
        {
            subject: aroha,
            gains: [
                {
                    target: {kind: "scope", id: games.id, name: "Game servers", path: "/games", scopeKind: "group"},
                    permissions: ["config.read", "release.read", "instance.read"],
                },
                {
                    target: targetNorth,
                    permissions: ["instance.read", "console.read"],
                },
            ],
            loses: [],
        },
        {
            subject: pipeline,
            gains: [],
            loses: [],
        },
    ],
};
