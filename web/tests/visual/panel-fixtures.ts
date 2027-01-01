import type {Schema} from "../../src/api/client";

import {ago, principal, uuid} from "./fixtures";

/** A fictional panel connection and a completed dry-run plan. */

const {user} = principal();
const mira: Schema<"Actor"> = {kind: "user", id: uuid("mira"), name: user!.name};

export const panelConnection: Schema<"PanelConnection"> = {
    id: uuid("panel-connection/ptero"),
    name: "Game panel",
    product: "pterodactyl",
    address: "https://panel.example.com",
    hasApplicationKey: true,
    hasClientKey: true,
    verifiedAt: ago(4),
    createdAt: ago(60 * 24 * 20),
    updatedAt: ago(4),
};

export const panelConnections: Schema<"PanelConnection">[] = [panelConnection];

export const panelImport: Schema<"PanelImport"> = {
    id: uuid("panel-import/initial"),
    connectionId: panelConnection.id,
    scopeId: uuid("games"),
    environmentId: uuid("production"),
    provider: "docker",
    dryRun: true,
    state: "succeeded",
    total: 8,
    planned: 5,
    applied: 0,
    skipped: 0,
    unsupported: 2,
    failed: 0,
    author: mira,
    createdAt: ago(12),
    startedAt: ago(12),
    finishedAt: ago(11),
    updatedAt: ago(11),
};

export const panelImports: Schema<"PanelImport">[] = [panelImport];

export const panelImportItems: Schema<"PanelImportItem">[] = [
    {
        id: uuid("panel-item/node"),
        kind: "node",
        sourceId: "node:1",
        sourceName: "Node A",
        action: "create",
        status: "planned",
        targetKind: "label",
        message: "Nodes become target labels and allocation ports; enrol a machine separately.",
        details: {name: "Node A", maintenance: false, tags: [], allocations: 2},
    },
    {
        id: uuid("panel-item/server"),
        kind: "application",
        sourceId: "server:42",
        sourceName: "Lobby",
        action: "create",
        status: "planned",
        targetKind: "application",
        message: "The server becomes an application.",
        details: {
            slug: "11111111222233334444555555555555",
            serverUuid: "11111111-2222-3333-4444-555555555555", variables: 3, secrets: 1,
        },
    },
    {
        id: uuid("panel-item/template"),
        kind: "template",
        sourceId: "egg:3",
        sourceName: "Paper",
        action: "create",
        status: "planned",
        targetKind: "template",
        message: "The Egg would become a template version.",
        details: {eggId: 3, origin: "PTDL_v2", variables: 3},
    },
    {
        id: uuid("panel-item/variable"),
        kind: "variable",
        sourceId: "server:42:variable:RCON_PASSWORD",
        sourceName: "rcon-password",
        action: "create",
        status: "planned",
        targetKind: "secret",
        message: "Stored as an encrypted secret. Its value is not part of any report.",
        details: {name: "rcon-password", envVariable: "RCON_PASSWORD", type: "secret"},
    },
    {
        id: uuid("panel-item/release"),
        kind: "release",
        sourceId: "server:42",
        sourceName: "Lobby",
        action: "create",
        status: "planned",
        targetKind: "release",
        message: "The release pins the template, variables, secrets, and allocation port.",
        details: {template: "Paper", templateVersion: 1, port: 25565, variables: 3, secrets: 1},
    },
    {
        id: uuid("panel-item/schedule"),
        kind: "schedule",
        sourceId: "server:42:schedule:sched-1",
        sourceName: "Nightly",
        action: "unsupported",
        status: "unsupported",
        targetKind: "workflow",
        message: "Panel schedules are not converted. Create a Runtime workflow schedule instead.",
        details: {name: "Nightly", cron: "0 3 * * *"},
    },
    {
        id: uuid("panel-item/database"),
        kind: "database",
        sourceId: "server:42:database:db-1",
        sourceName: "lobby_db",
        action: "unsupported",
        status: "unsupported",
        targetKind: "datastore",
        message: "Panel databases are not imported. Register a datastore and bind its outputs instead.",
        details: {name: "lobby_db"},
    },
];
