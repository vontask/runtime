import type {Page, Route} from "@playwright/test";

import {accessOverview, accessSelf, accessSummary} from "./access-fixtures";
import * as ext from "./extension-fixtures";
import * as plugin from "./plugin-fixtures";
import * as data from "./fixtures";
import {uuid} from "./fixtures";
import {importProfiles, importSources, importTest} from "./import-fixtures";
import {mirror, mirrorOmissions, recovery, recoveryItems} from "./mirror-fixtures";
import {panelConnection, panelConnections, panelImport, panelImportItems, panelImports} from "./panel-fixtures";
import {bulkOperations, bulkPreview, contents} from "./group-fixtures";
import {quotaPreview, quotas} from "./quota-fixtures";
import {searchPreferences} from "./search-fixtures";
import {
    archivedTemplate,
    conversion,
    templates,
    templateUses,
    templateVersion,
    volumeListings,
} from "./template-fixtures";
import {RECOVERY_ENDPOINTS} from "./recovery-screens";
import {UPDATE_ENDPOINTS} from "./update-fixtures";
import {failedRun, nextRuns, run, runs, schedules, workflows} from "./workflow-fixtures";

type Handler = (address: URL, segments: readonly string[]) => unknown;

/** Replaces one endpoint. The key is the path below the workspace, or the full path for global endpoints. A
 * function answers from the address. */
export type Overrides = Readonly<Record<string, unknown>>;

export class Status {
    public constructor(public readonly status: number, public readonly body: unknown) {}
}

export function refuse(status: number, code: string, message: string): Status {
    return new Status(status, {error: {code, message, details: {}, requestId: "req_01HZX3"}});
}

function page<Item>(items: readonly Item[]): {readonly items: readonly Item[]} {
    return {items};
}

function choose<Item extends {readonly applicationId: string; readonly environmentId: string}>(
    items: readonly Item[],
    address: URL,
): readonly Item[] {
    const application = address.searchParams.get("applicationId");
    const environment = address.searchParams.get("environmentId");

    return items.filter(item => (application === null || item.applicationId === application)
        && (environment === null || item.environmentId === environment));
}

function find<Item extends {readonly id: string}>(items: readonly Item[], id: string | undefined): unknown {
    return items.find(item => item.id === id) ?? refuse(404, "not_found", "Not found.");
}

/** The installation and every workspace answer the same questions about their own records. */
function answerAudit(part: string | undefined): unknown {
    switch (part) {
        case "retention":
            return {};
        case "checkpoint":
            return data.checkpoint;
        case "verification":
            return {valid: true, intact: true, unproven: 0, checked: 18_204, pending: 3, checkpoint: data.checkpoint};
        case "health":
            return data.health;
        case "key":
            return data.auditKey;
        case "destinations":
            return page(data.destinations);
        default:
            return undefined;
    }
}

const INSTALLATION: Readonly<Record<string, unknown>> = {
    branding: data.branding,
    "identity-providers": {items: data.providers},
    users: page(data.accounts),
    "master-keys": data.masterKeys,
    "extensions/theme/active": new Status(204, undefined),
    "extensions/packages": page([]),
    "extensions/themes": page([]),
    "extensions/publisher-keys": page([]),
    "extensions/state": ext.EXTENSION_STATE,
    "extensions/available": page([plugin.AVAILABLE_PLUGIN]),
    ...RECOVERY_ENDPOINTS,
    ...UPDATE_ENDPOINTS,
};

const HANDLERS: Readonly<Record<string, Handler>> = {
    "": () => data.workspace,
    scopes: (_, [, id, part, detail]) => {
        switch (part) {
            case undefined:
                return page(data.scopes);
            case "move":
                return detail === "diff" ? data.diff : {...data.preview, violations: [], conflicts: []};
            case "contents":
                return contents(data.scopes, id ?? "");
            case "archive":
                return {groups: 0, applications: 1, instances: 2, violations: []};
            case "groups":
            case "members":
                return {items: [], incomplete: false};
            default:
                return page(data.entries.filter(item => item.scopeId === id));
        }
    },
    "bulk-operations": (_, [, id]) => id === "preview" ? bulkPreview : page(bulkOperations),
    access: (_, [, part]) => {
        switch (part) {
            case "overview":
                return accessOverview;
            case "self":
                return accessSelf;
            case "summary":
                return accessSummary;
            default:
                return refuse(404, "not_found", "Not found.");
        }
    },
    holds: () => page([]),
    "protected-paths": () => page([]),
    "import-sources": () => page(importSources),
    "import-profiles": (_, [, id, part]) => {
        if (id === undefined) {
            return page(importProfiles);
        }

        return part === "test" ? importTest : find(importProfiles, id);
    },
    mirror: (_, [, part]) => part === "withheld" ? page(mirrorOmissions) : mirror,
    "mirror-recoveries": (_, [, id, part]) => {
        if (id === undefined) {
            return page([recovery]);
        }

        return part === "items" ? page(recoveryItems) : find([recovery], id);
    },
    "panel-connections": (_, [, id]) => id === undefined ? page(panelConnections) : find([panelConnection], id),
    "panel-imports": (_, [, id, part]) => {
        if (id === undefined) {
            return page(panelImports);
        }

        return part === "items" ? page(panelImportItems) : find([panelImport], id);
    },
    quotas: (_, [, id]) => id === "preview" ? quotaPreview : page(quotas),
    "instance-access-requests": () => page([]),
    "instance-grants": () => page([]),
    environments: () => page(data.environments),
    monitoring: () => data.monitoring,
    agents: () => page(data.agents),
    capacity: () => data.capacity,
    enrolments: () => page(data.enrolments),
    targets: address => page(choose(data.targets, address)),
    instances: (address, [, id, part, detail]) => {
        const file = address.searchParams.get("path") ?? "";
        const directory = address.searchParams.has("volume") ? volumeListings : data.listings;

        if (part === "usage" && detail === "stream") {
            return data.usageStream(data.usage);
        }

        if (part === "usage") {
            return data.usage;
        }

        if (part === "metrics") {
            return data.metrics;
        }

        if (part === "crashes") {
            return data.crashes;
        }

        if (part === "console") {
            return data.consoleHistory;
        }

        if (part === "protected-paths") {
            return data.protectedPaths;
        }

        if (part === "files" && detail === undefined) {
            return directory[file] ?? refuse(404, "file_not_found", "The file does not exist.");
        }

        if (part === "files") {
            if (detail === "text") {
                return data.fileText(file);
            }

            return detail === "search" ? data.fileSearch : data.fileChange;
        }

        if (id !== undefined) {
            return find(data.instances, id);
        }

        const agent = address.searchParams.get("agentId");

        return page(choose(data.instances, address).filter(item => agent === null || item.agentId === agent));
    },
    deployments: (address, [, id, part]) => {
        const state = address.searchParams.get("state");

        if (part === "approval") {
            return {
                deploymentId: id,
                state: "succeeded",
                readiness: {ready: true, authors: [], requirements: [], blockers: []},
                decisions: [],
            };
        }

        return id === undefined
            ? page(choose(data.deployments, address).filter(item => state === null || item.state === state))
            : find(data.deployments, id);
    },
    operations: (_, [, id]) => id === undefined
        ? page([data.operation])
        : [data.operation, data.drained, data.takenOperation].find(item => item.id === id) ?? data.operation,
    releases: (address, [, id, part]) => {
        if (part === "manifest") {
            return data.manifest;
        }

        return id === undefined ? page(choose(data.releases, address)) : find(data.releases, id);
    },
    revisions: (_, [, number, part]) => {
        if (part === "entries") {
            return page([data.entries[8], data.entries[9]]);
        }

        return number === undefined
            ? page(data.revisions)
            : data.revisions.find(item => String(item.number) === number) ?? refuse(404, "not_found", "Not found.");
    },
    drafts: (_, [, id, part]) => {
        switch (part) {
            case "changes":
                return page(data.changes);
            case "preview":
                return data.preview;
            case "readiness":
                return data.lapsedReadiness;
            case "diff":
                return data.diff;
            default:
                return id === undefined ? page(data.drafts) : find(data.drafts, id);
        }
    },
    applications: (address, [, , , part]) => {
        if (part === "content") {
            return data.contents[address.searchParams.get("path") ?? ""]?.replace("120", "260") ?? "\u0000\u0001";
        }

        return data.effective(address.searchParams.get("environmentId") ?? "");
    },
    entries: (_, [, id, part]) => {
        const entry = data.entries.find(item => item.id === id);

        return part === "content"
            ? data.contents[entry?.path ?? ""] ?? ""
            : entry ?? refuse(404, "not_found", "Not found.");
    },
    workflows: (address, [, id, part]) => {
        if (id === undefined) {
            const scope = address.searchParams.get("scopeId");

            return page(workflows.filter(item => scope === null || item.scopeId === scope));
        }

        if (part === "schedules") {
            return page(schedules.filter(item => item.workflowId === id));
        }

        return find(workflows, id);
    },
    "workflow-runs": (address, [, id]) => {
        if (id !== undefined) {
            return id === failedRun.id ? failedRun : {...run, id};
        }

        const workflow = address.searchParams.get("workflowId");
        const state = address.searchParams.get("state");

        return page(runs.filter(item => (workflow === null || item.workflowId === workflow)
            && (state === null || item.state === state)));
    },
    "workflow-schedules": (_, [, id, part]) => part === "next-runs" ? nextRuns : find(schedules, id),
    "retained-data": (_, [, id, part]) => {
        if (id === undefined) {
            return {items: data.retained, moved: data.moved};
        }

        if (id === "retention") {
            return part === "preview" ? data.movedRetentionPreview : data.movedRetention;
        }

        return {...data.operation, id: uuid("operation/moved-erase"), kind: "erase", state: "queued", instanceId: id};
    },
    "instance-migrations": (address, [, id, part]) => {
        if (id === undefined) {
            const instance = address.searchParams.get("instanceId");

            return page(data.instanceMigrations.filter(item => instance === null
                || item.instanceId === instance
                || item.targetInstanceId === instance));
        }

        const found = data.instanceMigrations.find(item => item.id === id)
            ?? refuse(404, "not_found", "Not found.");

        if (part === "accept" || part === "cancel") {
            return {
                ...found,
                state: part === "accept" ? "accepted" : "cancelled",
                acceptedAt: part === "accept" ? data.NOW : undefined,
                finishedAt: data.NOW,
                updatedAt: data.NOW,
            };
        }

        return found;
    },
    transfers: (address, [, id]) => {
        const states = address.searchParams.getAll("state");
        const instance = address.searchParams.get("instanceId");

        if (id !== undefined) {
            return find(data.transfers, id);
        }

        // An instance's own page shows only what a test puts there.
        if (instance !== null) {
            return page([]);
        }

        return page(data.transfers.filter(({state, finishedAt}) => states.length === 0
            ? finishedAt === undefined
            : states.includes(state)));
    },
    // Only the tests about file jobs put any there.
    "file-jobs": () => page([]),
    registries: () => page(data.registries),
    datastores: (_, [, id, part, , action]) => {
        if (id === undefined) {
            return page(data.datastores);
        }

        switch (part) {
            case "outputs":
                return action === "reveal"
                    ? data.revealedDatastoreOutput
                    : {items: data.datastoreOutputs[id] ?? []};
            case "bindings":
                return page(data.datastoreBindings[id] ?? []);
            case "operations":
                return page(data.datastoreOperations[id] ?? []);
            case "usage":
                return {
                    datastoreId: id,
                    bindings: data.datastoreBindings[id] ?? [],
                    total: data.datastoreBindings[id]?.length ?? 0,
                };
            default:
                return find(data.datastores, id);
        }
    },
    templates: (address, [, id, part, version]) => {
        const hidden = address.searchParams.get("archived") !== "true";

        if (id === undefined) {
            return page(hidden ? templates : [...templates, archivedTemplate]);
        }

        if (id === "import") {
            return conversion;
        }

        switch (part) {
            case "versions":
                return version === undefined
                    ? page([3, 2, 1].map(templateVersion))
                    : templateVersion(Number(version));
            case "uses":
                return page(templateUses);
            default:
                return find([...templates, archivedTemplate], id);
        }
    },
    secrets: (_, [, id, part]) => {
        if (part === "versions") {
            return page(data.versions);
        }

        if (part === "variables") {
            return page(data.entries.filter(item => item.variable?.secret?.id === id));
        }

        return id === undefined ? page(data.secrets) : find(data.secrets, id);
    },
    variables: (_, [, , part]) => part === "preview" ? data.exposure : data.protection,
    retention: (_, [, part]) => part === "preview"
        ? {releases: 12, versions: 5, dueVersions: 2, size: 184_320_000}
        : {releaseCount: 50, releaseDays: 90, graceDays: 14},
    assets: (_, [, id, part]) => {
        if (part === "versions") {
            return page(data.assetVersions);
        }

        return id === undefined ? page(data.assets) : find(data.assets, id);
    },
    backups: (address, [, id, part]) => {
        if (id === "summary") {
            return data.backupSummary;
        }

        if (id !== undefined && part === "protect") {
            const found = data.backups.find(item => item.id === id);

            return found === undefined ? refuse(404, "not_found", "Not found.") : {...found, protected: true};
        }

        if (id !== undefined) {
            return find(data.backups, id);
        }

        const state = address.searchParams.get("state");
        const instance = address.searchParams.get("instanceId");
        const protectedOnly = address.searchParams.get("protected");

        return page(data.backups.filter(item =>
            (state === null || item.state === state)
            && (instance === null || item.instanceId === instance)
            && (protectedOnly === null || String(item.protected) === protectedOnly)));
    },
    "backup-policies": (_, [, id, part]) => {
        if (id !== undefined && part === "exemptions") {
            return page(data.backupExemptions.filter(item => item.policyId === id));
        }

        return id === undefined ? page(data.backupPolicies) : find(data.backupPolicies, id);
    },
    restores: (_, [, id]) => id === undefined ? page(data.backupRestores) : find(data.backupRestores, id),
    "backup-batches": (_, [, id]) => id === undefined ? page(data.backupBatches) : find(data.backupBatches, id),
    members: () => page(data.members),
    "group-mappings": () => page(data.mappings),
    grants: () => page(data.grants),
    tokens: () => page(data.tokens),
    roles: () => ({
        items: data.roles,
        warnings: [{
            permission: "config.write",
            message: "A change to startup commands can expose credentials when deployed.",
        }],
    }),
    proposals: (_, [, id, part]) => {
        if (part === "decisions") {
            return page(data.decisions);
        }

        return id === undefined ? page([]) : find([data.proposal, data.moveProposal], id);
    },
    policies: (_, [, id]) => page(id === undefined ? [] : data.policyVersions),
    // A workspace uses neither Loop nor discovery until one of its policies does.
    loop: () => page([]),
    discovery: () => page([]),
    "effective-policy": () => ({sources: []}),
    audit: (_, [, part]) => answerAudit(part) ?? page(data.audits),
};

async function answer(route: Route, result: unknown): Promise<void> {
    if (result instanceof Status) {
        if (result.status === 204) {
            await route.fulfill({status: 204});
        } else {
            await route.fulfill({status: result.status, json: result.body});
        }
    } else if (typeof result === "string") {
        await route.fulfill({contentType: "application/octet-stream", body: result});
    } else {
        await route.fulfill({json: result});
    }
}

declare global {
    interface Window {
        /** Adds an event to the open console, as the server would. */
        pushConsole: (event: string) => void;
        /** Closes the open console, as a lost connection would. */
        dropConsole: () => void;
        /** The position from which each console connection asked to continue. */
        consoleRequests: (string | null)[];
    }
}

export function encodeOutput(output: typeof data.consoleOutput): string {
    return `id: ${output.next}\nevent: output\ndata: ${JSON.stringify(output)}\n\n`;
}

/** A fulfilled route cannot stay open, so an open console is imitated inside the page. */
async function openConsole(target: Page): Promise<void> {
    await target.addInitScript(first => {
        const original = window.fetch.bind(window);

        window.consoleRequests = [];

        window.fetch = (input, init) => {
            if (!(input instanceof Request) || !input.url.includes("/console/stream")) {
                return original(input, init);
            }

            window.consoleRequests.push(input.headers.get("Last-Event-ID"));

            const encoder = new TextEncoder();

            const body = new ReadableStream<Uint8Array>({
                start: controller => {
                    window.pushConsole = event => controller.enqueue(encoder.encode(event));
                    window.dropConsole = () => controller.error(new TypeError("network error"));

                    if (window.consoleRequests.length === 1) {
                        window.pushConsole(first);
                    }
                },
            });

            return Promise.resolve(new Response(body, {headers: {"Content-Type": "text/event-stream"}}));
        };
    }, encodeOutput(data.consoleOutput));
}

/** Answers the API from fixtures. A request that no fixture covers fails, so a missing one is noticed. */
export async function serve(target: Page, overrides: Overrides = {}): Promise<void> {
    await target.clock.setFixedTime(data.NOW);

    if (!Object.keys(overrides).some(key => key.endsWith("/console/stream"))) {
        await openConsole(target);
    }

    await target.route("**/extensions/*/theme.css", route => route.fulfill({
        status: 200,
        contentType: "text/css",
        body: "",
    }));

    await target.route("**/api/v1/**", async route => {
        const address = new URL(route.request().url());
        const path = address.pathname.replace("/api/v1/", "");
        const prefix = `workspaces/${data.workspace.id}`;
        const local = path.startsWith(prefix) ? path.slice(prefix.length + 1) : path;

        const override = overrides[`${route.request().method()} ${local}`] ?? overrides[local];

        if (override !== undefined) {
            await answer(route, typeof override === "function" ? await (override as Handler)(address, []) : override);

            return;
        }

        const measured = local.endsWith("/usage/stream") ? overrides[local.replace(/\/stream$/, "")] : undefined;

        if (measured !== undefined) {
            await answer(route, data.usageStream(measured as typeof data.usage));

            return;
        }

        if (local === "events") {
            // The connection stays open and silent, which is what an idle workspace looks like.
            await new Promise(resolve => target.once("close", resolve));

            return;
        }

        if (path in INSTALLATION) {
            await answer(route, INSTALLATION[path]);
        } else if (path === "me") {
            await answer(route, data.principal());
        } else if (path === "setup") {
            await answer(route, {required: false});
        } else if (path === "sign-in-methods") {
            await answer(route, data.methods);
        } else if (path === "me/security") {
            await answer(route, data.security);
        } else if (path === "me/file-search") {
            await answer(route, searchPreferences);
        } else if (path === "me/ssh-keys") {
            await answer(route, {items: data.sshKeys});
        } else if (path === "version") {
            await answer(route, {version: "0.4.0"});
        } else if (path === "audit" || path.startsWith("audit/")) {
            await answer(route, answerAudit(path.split("/")[1]) ?? page(data.installationAudits));
        } else {
            const segments = local.split("/");
            const handler = path.startsWith(prefix) ? HANDLERS[segments[0] ?? ""] : undefined;

            await answer(route, handler === undefined
                ? refuse(500, "missing_fixture", `No fixture answers ${local}.`)
                : handler(address, segments));
        }
    });
}
