import type {Schema} from "../../src/api/client";

import {ago, principal, uuid} from "./fixtures";

/** Fictional import profiles of the workspace, and one source that the operator offers. */

const {user} = principal();
const mira: Schema<"Actor"> = {kind: "user", id: uuid("mira"), name: user!.name};

export const importProfiles: Schema<"ImportProfile">[] = [
    {
        id: uuid("import-profile/dvc"),
        reference: `workspace:${uuid("import-profile/dvc")}`,
        name: "dvc",
        region: "eu-central-1",
        bucket: "northreach-assets",
        prefix: "",
        pathStyle: false,
        author: mira,
        createdAt: ago(60 * 24 * 3),
        updatedAt: ago(60 * 24 * 3),
    },
    {
        id: uuid("import-profile/panel"),
        reference: `workspace:${uuid("import-profile/panel")}`,
        name: "panel-backups",
        endpoint: "https://s3.example.com",
        region: "us-east-1",
        bucket: "panel-backups",
        prefix: "games",
        pathStyle: true,
        testedAt: ago(60 * 5),
        passed: true,
        author: mira,
        createdAt: ago(60 * 24 * 12),
        updatedAt: ago(60 * 24 * 2),
    },
];

export const importSources: Schema<"ImportSource">[] = [
    ...importProfiles.map(({reference, name}) => ({reference, name, origin: "workspace" as const})),
    {reference: "previous-panel", name: "previous-panel", origin: "installation"},
];

export const importTest: Schema<"ImportProfileTest"> = {
    passed: false,
    steps: [
        {name: "list", outcome: "passed"},
        {name: "read", outcome: "failed", code: "forbidden", message: "The key lacks the permission s3:GetObject."},
    ],
};
