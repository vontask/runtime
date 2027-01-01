import type {Schema} from "../../src/api/client";
import {ago, uuid} from "./fixtures";

const author: Schema<"Actor"> = {kind: "user", id: uuid("mira"), name: "Mira Okafor"};
const GIB = 1024 ** 3;

export const quotas: readonly Schema<"Quota">[] = [
    {
        id: uuid("quota/groups"),
        scopeId: uuid("root"),
        scopePath: "/",
        resource: "groups",
        unit: "count",
        limit: 10,
        author,
        createdAt: ago(60 * 24 * 20),
        updatedAt: ago(60 * 24 * 20),
    },
    {
        id: uuid("quota/backup-bytes"),
        scopeId: uuid("games"),
        scopePath: "/games",
        principalKind: "user",
        principalId: uuid("jonas"),
        principalName: "Jonas Lindqvist",
        resource: "backup_bytes",
        unit: "bytes",
        limit: 100 * GIB,
        author,
        createdAt: ago(60 * 24 * 10),
        updatedAt: ago(60 * 24 * 10),
    },
];

const resources: readonly Schema<"QuotaResource">[] = [
    "instances", "backups", "backup_bytes", "applications", "environments", "groups", "templates",
    "assets", "asset_bytes", "datastores", "workflows",
];

export const quotaPreview: Schema<"QuotaPreview"> = {
    scopeId: uuid("root"),
    scopePath: "/",
    principalKind: "user",
    principalId: uuid("mira"),
    principalName: "Mira Okafor",
    resources: resources.map(resource => {
        const unit: Schema<"QuotaUnit"> = resource === "backup_bytes" || resource === "asset_bytes"
            ? "bytes"
            : "count";

        if (resource === "groups") {
            return {
                resource,
                unit,
                limits: [{
                    quotaId: uuid("quota/groups"),
                    scopeId: uuid("root"),
                    scopePath: "/",
                    limit: 10,
                    used: 4,
                    remaining: 6,
                }],
            };
        }

        if (resource === "backup_bytes") {
            return {
                resource,
                unit,
                limits: [{
                    quotaId: uuid("quota/backup-bytes"),
                    scopeId: uuid("games"),
                    scopePath: "/games",
                    principalKind: "user",
                    principalId: uuid("jonas"),
                    principalName: "Jonas Lindqvist",
                    limit: 100 * GIB,
                    used: 12 * GIB,
                    remaining: 88 * GIB,
                }],
            };
        }

        return {resource, unit, limits: []};
    }),
};
