import type {Schema} from "../../src/api/client";

import {ago, principal, uuid} from "./fixtures";

/** A fictional mirror of the workspace and a recovery that waits for what the repository never holds. */

const {user} = principal();
const mira: Schema<"Actor"> = {kind: "user", id: uuid("mira"), name: user!.name};
const COMMIT = "4f2a9c1d7b3e8a605c94d1f27ab6e0385d9c4a71";

export const mirror: Schema<"Mirror"> = {
    id: uuid("mirror"),
    url: "git@github.com:studio/runtime-mirror.git",
    branch: "main",
    enabled: true,
    state: "current",
    credential: {
        kind: "ssh_key",
        generated: true,
        publicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHgq3mPZ0vJ4mXw9pV1c8sQe2bYdKf6aN7rLtU5oIxWe",
    },
    hostKeys: [{
        algorithm: "ssh-ed25519",
        fingerprint: "SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU",
        publicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5",
    }],
    includeAllowed: false,
    publishedRevision: 42,
    mirroredRevision: 42,
    pendingRevisions: 0,
    commit: COMMIT,
    mirroredAt: ago(6),
    checkedAt: ago(2),
    withheldEntries: 2,
    attempts: 0,
    author: mira,
    createdAt: ago(60 * 24 * 9),
    updatedAt: ago(60 * 24),
};

export const failingMirror: Schema<"Mirror"> = {
    ...mirror,
    state: "failing",
    mirroredRevision: 39,
    pendingRevisions: 3,
    behindSince: ago(50),
    attempts: 4,
    code: "access_denied",
    nextAttemptAt: ago(-8),
    withheldEntries: 0,
};

const {credential: _discarded, ...redirected} = mirror;

export const redirectedMirror: Schema<"Mirror"> = {
    ...redirected,
    url: "https://git.example.com/studio/runtime-mirror.git",
    hostKeys: [],
    state: "credential_required",
    mirroredRevision: 0,
    pendingRevisions: 42,
    withheldEntries: 0,
};

export const divergedMirror: Schema<"Mirror"> = {
    ...mirror,
    state: "diverged",
    mirroredRevision: 39,
    pendingRevisions: 3,
    behindSince: ago(50),
    withheldEntries: 0,
    divergence: {code: "foreign_commits", commit: COMMIT, acceptable: true, detectedAt: ago(20)},
};

export const mirrorOmissions: Schema<"MirrorOmission">[] = [
    {entryId: uuid("omitted/1"), scopeId: uuid("games"), kind: "file", path: "config/relay.yml", reason: "credential"},
    {
        entryId: uuid("omitted/2"),
        scopeId: uuid("games"),
        environmentId: uuid("production"),
        kind: "variable",
        path: "WEBHOOK_URL",
        reason: "allowed_credential",
    },
];

export const recovery: Schema<"MirrorRecovery"> = {
    id: uuid("recovery"),
    url: mirror.url,
    branch: "main",
    commit: COMMIT,
    source: {
        workspaceId: uuid("former"),
        name: "Tidewater",
        slug: "tidewater",
        revision: 42,
        publishedAt: ago(90),
        format: 1,
    },
    dryRun: false,
    state: "waiting",
    total: 24,
    missing: 2,
    applied: 17,
    skipped: 1,
    failed: 0,
    author: mira,
    createdAt: ago(15),
    updatedAt: ago(14),
};

export const recoveryItems: Schema<"MirrorRecoveryItem">[] = [
    {
        id: uuid("recovery/secret"),
        kind: "secret",
        action: "supply",
        status: "missing",
        name: "database-password",
        scopePath: "games/survival",
        environment: "production",
        uses: 3,
    },
    {
        id: uuid("recovery/asset"),
        kind: "asset",
        action: "supply",
        status: "missing",
        name: "world-template.zip",
        scopePath: "games",
        digest: "9b74c9897bac770ffc029102a200c5de1cf2a0b7c4f3f5a1d2e6b8c0a4d7e915",
        size: 48_211_004,
        uses: 1,
    },
];
