import AxeBuilder from "@axe-core/playwright";
import {expect, test, type Locator, type Page} from "@playwright/test";

import type {Schema} from "../../src/api/client";

import {accessBulkPreview} from "./access-fixtures";
import {BRANDING_SCREENS} from "./branding-screens";
import {EXTENSION_SCREENS} from "./extension-screens";
import * as data from "./fixtures";
import {assetVersions, changes, credentialFindings, heldVersion, preview, principal, uuid} from "./fixtures";
import {
    bulkOperations,
    bulkResults,
    groupProposal,
    MIXED,
    pausedBulk,
    vacant,
    winter,
} from "./group-fixtures";
import {BUSY_SCREENS} from "./busy-screens";
import {CREATE_SCREENS} from "./create-screens";
import {FLEET_SCREENS} from "./fleet-screens";
import {LOOP_SCREENS} from "./loop-screens";
import {SIZES, type Screen} from "./screen";
import {encodeOutput, refuse, serve, Status, type Overrides} from "./serve";
import {divergedMirror, failingMirror, mirror, recovery, redirectedMirror} from "./mirror-fixtures";
import {panelImport} from "./panel-fixtures";
import {RECOVERY_SCREENS} from "./recovery-screens";
import {savedSearch, searchResult} from "./search-fixtures";
import {archivedTemplate, EGG, reinstalled} from "./template-fixtures";
import {UPDATE_SCREENS} from "./update-screens";
import {failedRun, run} from "./workflow-fixtures";

const OUTPUT = "../.data/screenshots";

const EMPTY = {items: []};

const ARCHIVED: Overrides = {
    scopes: (address: URL) => ({
        items: address.searchParams.has("deleted") ? [...data.scopes, ...data.formerScopes] : data.scopes,
    }),
};

const north = uuid("northreach");
const base = "/tidewater";

const FRESH: Overrides = {
    "": {
        id: uuid("workspace"),
        slug: "tidewater",
        name: "Tidewater",
        rootScopeId: uuid("root"),
        revision: 0,
        createdAt: "2026-11-30T04:00:00Z",
    },
    scopes: {
        items: [{
            id: uuid("root"),
            kind: "root",
            slug: "root",
            name: "Tidewater",
            path: "/",
            includes: false,
            createdAt: "2026-11-30T04:00:00Z",
        }],
    },
    environments: EMPTY,
    agents: EMPTY,
    enrolments: EMPTY,
    instances: EMPTY,
    targets: EMPTY,
    deployments: EMPTY,
    drafts: EMPTY,
    capacity: {agents: [], unsatisfied: []},
};

/** A workspace whose administrators have asked for approvals. */
const GOVERNED: Overrides = {
    policies: {items: data.policies},
    "effective-policy": data.effectivePolicy,
    proposals: {items: data.proposals},
    [`drafts/${uuid("draft")}`]: data.submittedDraft,
};

const REVIEW = `${base}/proposals/${uuid("proposal")}`;
const HELD = `deployments/${uuid("deployment/held")}`;

function review(update: Partial<typeof data.proposal>, decisions = data.decisions): Overrides {
    return {
        ...GOVERNED,
        [`proposals/${uuid("proposal")}`]: {...data.proposal, ...update},
        [`proposals/${uuid("proposal")}/decisions`]: {items: decisions},
    };
}

function hold(received: number): Overrides {
    return {...GOVERNED, [HELD]: data.heldDeployment, [`${HELD}/approval`]: data.deploymentApproval(received)};
}

/** A draft whose file holds credentials under rules that are newer than the draft. */
const DETECTED: Overrides = {
    [`drafts/${uuid("draft")}/preview`]: {
        ...preview,
        conflicts: [],
        violations: [{
            introduced: true,
            code: "credentials_detected",
            message: "This change seems to hold credentials. Decide what happens to them.",
            path: "plugins/claims.json",
            changeId: changes[0]!.id,
        }],
    },
    [`PUT drafts/${uuid("draft")}/changes/${changes[0]!.id}/credentials`]: new Status(422, {
        error: {
            code: "credentials_detected",
            message: "This content seems to hold credentials.",
            details: {findings: credentialFindings},
            requestId: "req_01HZX3",
        },
    }),
};

async function decideCredentials(page: Page): Promise<void> {
    await page.getByRole("button", {name: "Decide about plugins/claims.json"}).click();
    await expect(page.getByRole("dialog")).toContainText("3 values look like credentials");
}

const EXAMINED: Overrides = {
    [`assets/${uuid("asset/claims")}/versions`]: {items: [
        heldVersion,
        {...assetVersions[1]!, examination: "pending"},
        assetVersions[2]!,
    ]},
};

/** The details beside a list, which a narrow window shows as a drawer. */
function detailsOf(page: Page): Locator {
    const name: RegExp = / details$/;

    return page.getByRole("region", {name}).or(page.getByRole("dialog", {name}));
}

async function openHeld(page: Page): Promise<void> {
    await page.getByRole("button", {name: "claims.jar", exact: true}).click();
    await expect(detailsOf(page).getByText("Holds credentials")).toBeVisible();
}

const NEEDS_APPROVAL = new Status(409, {
    error: {
        code: "approval_required",
        message: "A policy requires approval.",
        details: {requirements: data.moveProposal.readiness!.requirements},
        requestId: "req_01HZX3",
    },
});

async function openAction(page: Page, menu: string, item: string): Promise<void> {
    await page.getByRole("button", {name: menu}).click();
    await page.getByRole("menuitem", {name: item}).click();
    await expect(page.getByRole("dialog")).toBeVisible();
}

/** Chooses an entry of a list that can be searched. */
async function pick(page: Page, label: string, option: string): Promise<void> {
    await page.getByRole("dialog").getByLabel(label, {exact: true}).click();
    await page.getByRole("option", {name: option}).click();
}

const WINTER = `${base}/scopes/${winter.id}`;

const ARENA = `${base}/scopes/${uuid("arena")}/state`;

async function awaitPreview(page: Page): Promise<void> {
    await expect(page.getByRole("region", {name: "What would change"})).toBeVisible();
}

const SESSION = `instances/${uuid("instance/north/production/1")}`;

const PEER = `${base}/${SESSION}`;
const PEER_INSTANCE = data.instances.find(item => SESSION.endsWith(item.id))!;

/** Chooses the explorer, which a narrow window offers in a menu. */
async function explore(page: Page, size: keyof typeof SIZES): Promise<void> {
    if (size === "phone") {
        await page.getByRole("button", {name: "View and more"}).click();
        await page.getByRole("menuitem", {name: "Explorer"}).click();
    } else {
        await page.getByText("Explorer", {exact: true}).click();
    }
}

/** Starts the conversion from the tree, or from the open folder where a narrow window shows no tree. */
async function convertVariables(page: Page, size: keyof typeof SIZES): Promise<void> {
    if (size === "phone") {
        await page.getByRole("link", {name: "Variables"}).click();
        await page.getByRole("button", {name: "Convert"}).click();
    } else {
        await page.getByRole("treeitem", {name: "Variables"}).click({button: "right"});
        await page.getByRole("menuitem", {name: "Convert variables"}).click();
    }
}

const STOPPED = {
    ...data.instances.find(item => SESSION.endsWith(item.id))!,
    desired: {...data.instances[0]!.desired, running: false},
    observed: {...data.instances[0]!.observed, state: "stopped", ready: false},
};

/** An instance that its agent changed after the approval of the deployment had been withdrawn. */
const DEVIATING: Schema<"Instance"> = {
    ...data.instances.find(item => SESSION.endsWith(item.id))!,
    observed: {
        ...data.instances.find(item => SESSION.endsWith(item.id))!.observed,
        releaseId: uuid("release/earlier"),
    },
    deviation: {
        releaseId: uuid("release/earlier"),
        operationId: reinstalled.id,
        deploymentId: uuid("deployment/held"),
        state: "cancelled",
        code: "approval_required",
    },
    unenforced: {action: "quarantine", provider: "docker", missing: ["ports"]},
};

const SEVERED: Schema<"Operation"> = {
    ...reinstalled,
    kind: "deploy",
    state: "cancelled",
    code: "approval_required",
    message: "The deployment waits for approval again.",
    attempt: 2,
    attempts: [
        {
            attempt: 1,
            agentId: uuid("syd-02"),
            state: "expired",
            startedAt: "2026-11-30T03:40:00Z",
            finishedAt: "2026-11-30T03:41:00Z",
            evidence: {phase: "ended", status: "succeeded", receivedAt: "2026-11-30T03:52:00Z"},
        },
        {
            attempt: 2,
            agentId: uuid("syd-02"),
            state: "expired",
            startedAt: "2026-11-30T03:42:00Z",
            finishedAt: "2026-11-30T03:43:00Z",
            evidence: {phase: "ended", status: "cancelled", code: "lease_expired", receivedAt: "2026-11-30T03:52:00Z"},
        },
    ],
};

/** Files reached the running application, and two of its change hooks still wait. */
const WAITING: Schema<"Instance"> = {
    ...data.instances.find(item => SESSION.endsWith(item.id))!,
    observed: {
        ...data.instances.find(item => SESSION.endsWith(item.id))!.observed,
        pendingHooks: [{name: "tide", reason: "deferred"}, {name: "permissions", reason: "failed"}],
    },
};

const HOOKED: Schema<"Operation"> = {
    ...reinstalled,
    kind: "deploy",
    state: "succeeded",
    changeHooks: [
        {name: "tide", state: "succeeded", files: 3},
        {name: "permissions", state: "failed", files: 1},
        {name: "economy", state: "deferred", files: 2},
    ],
    events: [
        {
            attempt: 1,
            sequence: 1,
            stage: "change",
            message: "Reloaded Tide.",
            at: "2026-11-30T03:41:00Z",
            hook: {phase: "change", rule: "tide", kind: "console", state: "succeeded", try: 1, milliseconds: 320},
        },
    ],
};

const RULED: Overrides = {
    [`applications/${uuid("northreach")}/effective`]: (address: URL) => ({
        ...data.effective(address.searchParams.get("environmentId") ?? ""),
        workload: {
            ...data.effective(address.searchParams.get("environmentId") ?? "").workload,
            hooks: {changes: {rules: {tide: {kind: "console", command: "tide reload", paths: ["plugins/Tide/**"]}}}},
        },
    }),
};

/** Filters the activity of one place, and waits until the server is asked about that place again. */
async function narrowActivity(page: Page, place: string): Promise<void> {
    await expect(page.getByRole("table", {name: "Activity"})).toBeVisible();

    const asked = page.waitForRequest(request => request.url().includes(place)
        && request.url().includes("outcome=succeeded"));

    await page.getByText("Succeeded", {exact: true}).click();
    await asked;
}

/** Opens the notes, changes them, and saves. */
async function editNotes(page: Page): Promise<void> {
    await page.locator(".cm-content").click();
    await page.keyboard.press("Control+End");
    await page.keyboard.type("Order more lamp oil.");
    await page.getByRole("button", {name: "Save"}).click();
}

const WORKLOAD = `${base}/scopes/${north}/configuration?env=production&item=workload:workload`;

const REMOVED = "southmere-production-3";

async function editWorkload(page: Page): Promise<void> {
    await page.getByRole("region", {name: "Layers"}).getByRole("button", {name: "Edit"}).click();
    await expect(page.getByLabel("Memory", {exact: true})).toHaveValue("12 GiB");
}

const TEMPLATE = `${base}/templates/${uuid("template/blockfield")}`;

async function readEgg(page: Page): Promise<void> {
    await page.getByLabel("Egg", {exact: true}).fill(EGG);
    await page.getByRole("button", {name: "Read the Egg"}).click();
    await expect(page.getByRole("heading", {name: "What became of the Egg"})).toBeFocused();
}

/** Every instance of the south, stopped, so that one of them can receive a volume. */
const RESTING: Overrides = {
    instances: {
        items: data.instances.map(item => item.applicationId === uuid("southmere")
            ? {...item, agentId: uuid("syd-02"), desired: {...item.desired, running: false}}
            : {...item, agentId: uuid("syd-02")}),
    },
};

const NO_MIRROR = refuse(404, "not_found", "No mirror.");

const NIGHTLY = `${base}/workflows/${uuid("workflow/nightly")}`;

const SCREENS: readonly Screen[] = [
    ...RECOVERY_SCREENS,
    ...UPDATE_SCREENS,
    ...BRANDING_SCREENS,
    ...EXTENSION_SCREENS,
    {name: "workflows", path: `${base}/workflows`},
    {name: "workflows-empty", path: `${base}/workflows`, overrides: {workflows: EMPTY}},
    {
        name: "workflow-new",
        path: `${base}/workflows`,
        act: async page => {
            await page.getByRole("button", {name: "New workflow"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog.getByText("They run in this order.")).toBeVisible();
            await dialog.getByLabel("Name", {exact: true}).fill("Weekly game backup");
        },
    },
    {
        name: "workflow",
        path: NIGHTLY,
        act: async page => {
            await expect(page.getByText("save-all flush")).toBeVisible();
            await expect(page.getByText("0 3 * * *")).toBeVisible();
        },
    },
    {
        name: "workflow-schedule-new",
        path: NIGHTLY,
        act: async page => {
            await page.getByRole("button", {name: "New schedule"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog.getByLabel("Cron expression")).toHaveValue("0 3 * * *");
            await dialog.getByLabel("Time zone").fill("Europe/Berlin");
        },
    },
    {
        name: "workflow-next-runs",
        path: NIGHTLY,
        act: async page => {
            await page.getByRole("button", {name: /^Actions for the schedule/}).first().click();
            await page.getByRole("menuitem", {name: /next runs/i}).click();
            await expect(page.getByRole("dialog").getByRole("listitem").first()).toBeVisible();
        },
    },
    {
        name: "workflow-run",
        path: `${base}/workflow-runs/${run.id}`,
        act: async page => {
            await expect(page.getByText("northreach-production-1").first()).toBeVisible();
            await page.getByRole("heading", {name: /^Step 1/}).scrollIntoViewIfNeeded();
        },
    },
    {
        name: "workflow-run-failed",
        path: `${base}/workflow-runs/${failedRun.id}`,
        act: async page => {
            await expect(page.getByText("The failure limit of 1 was reached.").first()).toBeVisible();
            await page.getByRole("heading", {name: /^Step 1/}).scrollIntoViewIfNeeded();
        },
    },
    {
        name: "group-mixed",
        path: `${WINTER}/state`,
        overrides: MIXED,
        act: async (page, size) => {
            if (size === "desktop") {
                await page.getByRole("treeitem", {name: "Survival. Belongs to Game servers"}).focus();
                await page.keyboard.press("ArrowRight");
            }

            await expect(page.getByRole("heading", {name: "Also included"})).toBeVisible();
        },
    },
    {name: "group-instances", path: `${WINTER}/instances`, overrides: MIXED},
    {
        name: "group-reason",
        path: `${WINTER}/instances`,
        overrides: MIXED,
        act: async page => {
            await page.getByRole("button", {name: "Explain why northreach-production-1 is here"}).click();
            await expect(page.getByText("Shortest way")).toBeVisible();
        },
    },
    {name: "group-configuration", path: `${WINTER}/configuration`, overrides: MIXED},
    {name: "group-vacant", path: `${base}/scopes/${vacant.id}/configuration`, overrides: MIXED},
    {name: "application-also", path: ARENA, overrides: MIXED},
    {
        name: "group-include",
        path: ARENA,
        overrides: MIXED,
        act: async page => {
            await openAction(page, "More for Arena", "Add to group");
            await pick(page, "Group", "Winter event");
            await awaitPreview(page);
        },
    },
    {
        name: "group-home",
        path: ARENA,
        overrides: MIXED,
        act: async page => {
            await openAction(page, "More for Arena", "Move");
            await pick(page, "Move to", "Winter event");
            await awaitPreview(page);
        },
    },
    {
        name: "group-rule",
        path: `${WINTER}/state`,
        overrides: MIXED,
        act: async page => {
            await page.getByRole("button", {name: "Edit rule"}).click();
            await awaitPreview(page);
        },
    },
    {
        name: "group-drop",
        path: ARENA,
        overrides: MIXED,
        act: async (page, size) => {
            if (size === "phone") {
                return;
            }

            await page.getByRole("treeitem", {name: "Arena", exact: true})
                .dragTo(page.getByRole("treeitem", {name: "Winter event"}));

            await expect(page.getByRole("dialog", {name: "Put Arena into Winter event?"})).toBeVisible();
        },
    },
    {name: "members-mixed", path: `${base}/settings/members`, overrides: MIXED},
    {
        name: "grant-mixed",
        path: `${base}/settings/members`,
        overrides: MIXED,
        act: async page => {
            await page.getByRole("button", {name: /^Actions for /}).nth(1).click();
            await page.getByRole("menuitem", {name: "Give access"}).click();
            await page.getByLabel("Application or group").selectOption("Winter event");
            await expect(page.getByText("Belongs to Winter event")).toBeVisible();
        },
    },
    {
        name: "instance-access",
        path: PEER,
        act: async page => openAction(page, "Actions for northreach-production-1", "Give access"),
    },
    {
        name: "proposal-group",
        path: REVIEW,
        overrides: {...MIXED, ...review(groupProposal, [])},
    },
    {
        name: "bulk-operations",
        path: `${base}/bulk-operations`,
        overrides: {"bulk-operations": {items: bulkOperations}},
    },
    {name: "bulk-empty", path: `${base}/bulk-operations`, overrides: {"bulk-operations": EMPTY}},
    {
        name: "bulk-operation",
        path: `${base}/bulk-operations/${pausedBulk.id}`,
        overrides: {
            [`bulk-operations/${pausedBulk.id}`]: pausedBulk,
            [`bulk-operations/${pausedBulk.id}/results`]: {items: bulkResults},
        },
    },
    {name: "templates", path: `${base}/templates`},
    {name: "panels", path: `${base}/panels`},
    {
        name: "panels-new-connection",
        path: `${base}/panels`,
        act: async page => {
            await page.getByRole("button", {name: "Add connection"}).click();
            await expect(page.getByRole("dialog")).toContainText("Add a panel connection");
        },
    },
    {
        name: "panels-new-import",
        path: `${base}/panels`,
        act: async page => {
            await page.getByRole("button", {name: "Preview an import"}).click();
            await expect(page.getByRole("dialog")).toContainText("Import from a panel");
        },
    },
    {
        name: "panel-import",
        path: `${base}/panels/${panelImport.id}`,
        act: page => expect(page.getByText("Stored as an encrypted secret")).toBeVisible(),
    },
    {name: "templates-empty", path: `${base}/templates`, overrides: {templates: EMPTY}},
    {
        name: "templates-archived",
        path: `${base}/templates`,
        act: async page => {
            await page.getByText("With archived", {exact: true}).click();
            await expect(page.getByText(archivedTemplate.name)).toBeVisible();
        },
    },
    {
        name: "template",
        path: TEMPLATE,
        act: page => expect(page.getByText("Most players", {exact: true})).toBeVisible(),
    },
    {
        name: "template-report",
        path: `${TEMPLATE}/definition?version=1`,
        act: async page => {
            await expect(page.getByText("is shown as text")).toBeVisible();
            await page.getByRole("heading", {name: "Import report"}).scrollIntoViewIfNeeded();
        },
    },
    {name: "template-versions", path: `${TEMPLATE}/versions`},
    {name: "template-uses", path: `${TEMPLATE}/uses`},
    {name: "template-archived", path: `${base}/templates/${archivedTemplate.id}`},
    {
        name: "template-archive",
        path: TEMPLATE,
        act: page => openAction(page, "Template actions", "Archive"),
    },
    {
        name: "template-upgrade",
        path: `${TEMPLATE}/uses`,
        act: async page => {
            await page.getByRole("button", {name: "Upgrade"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog.getByText("The installation differs")).toBeVisible();
            await expect(dialog.getByRole("button", {name: "Preview in a draft"})).toBeDisabled();
            await dialog.getByLabel("Server name").fill("Northreach");
            await expect(dialog.getByRole("button", {name: "Preview in a draft"})).toBeEnabled();
        },
    },
    {
        name: "template-new",
        path: `${base}/templates/new`,
        act: page => expect(page.locator(".cm-content")).toContainText("workload"),
    },
    {
        name: "template-new-refused",
        path: `${base}/templates/new`,
        overrides: {
            "POST templates": new Status(422, {
                error: {
                    code: "template_invalid",
                    message: "The definition is invalid.",
                    details: {
                        violations: [
                            {code: "invalid_workload", path: "workload.image", message: "An image is required."},
                            {code: "unknown_variable", path: "files.0", message: "It refers to an unknown variable."},
                        ],
                    },
                    requestId: "req_01HZX3",
                },
            }),
        },
        act: async page => {
            await page.getByLabel("Name", {exact: true}).fill("Proxy");
            await page.getByRole("button", {name: "Create template"}).click();
            await expect(page.getByText("could never be part of a release")).toBeVisible();
            await page.getByText("could never be part of a release").scrollIntoViewIfNeeded();
        },
    },
    {
        name: "template-version-preview",
        path: `${TEMPLATE}/new`,
        act: async page => {
            await page.getByText("Preview", {exact: true}).click();
            await expect(page.getByText("Most players")).toBeVisible();
            await page.getByText("JSON", {exact: true}).click();
            await expect(page.locator(".cm-content")).toContainText("workload");
            await page.getByText("Preview", {exact: true}).click();
        },
    },
    {name: "egg-import", path: `${base}/templates/import`},
    {
        name: "egg-import-refused",
        path: `${base}/templates/import`,
        overrides: {
            "POST templates/import": refuse(422, "egg_invalid", "The content is neither a JSON nor a YAML Egg."),
        },
        act: async page => {
            await page.getByLabel("Egg", {exact: true}).fill("Not an Egg");
            await page.getByRole("button", {name: "Read the Egg"}).click();
            await expect(page.getByRole("alert")).toContainText("neither");
        },
    },
    {name: "egg-review", path: `${base}/templates/import`, act: readEgg},
    {
        name: "egg-review-script",
        path: `${base}/templates/import`,
        act: async page => {
            await readEgg(page);
            await page.getByRole("heading", {name: "Installation script"}).scrollIntoViewIfNeeded();
        },
    },
    {
        name: "template-apply",
        path: `${TEMPLATE}/apply`,
        act: async page => {
            await expect(page.getByText("Still needed: Server name, Remote console password")).toBeVisible();
            await page.getByLabel("Name", {exact: true}).fill("Blockfield east");
            await page.getByLabel("Server name").fill("Blockfield east");
            await page.getByLabel("Most players").fill("900");
            await expect(page.getByText("from 1 to 500").first()).toBeVisible();
        },
    },
    {
        name: "instance-reinstall",
        path: PEER,
        act: async page => {
            await openAction(page, "Actions for northreach-production-1", "Reinstall");
            await expect(page.getByRole("dialog")).toContainText("world and player-backups");
        },
    },
    {
        name: "operation-reinstall",
        path: `${base}/operations/${reinstalled.id}`,
        overrides: {[`operations/${reinstalled.id}`]: reinstalled},
        act: page => expect(page.getByText("<b>Markup is text here as well</b>")).toBeVisible(),
    },
    {
        name: "operation-takeover",
        path: `${base}/operations/${data.takenOperation.id}`,
        overrides: {[`operations/${data.takenOperation.id}`]: data.takenOperation},
        act: async page => {
            await expect(page.getByRole("heading", {name: "Data from a removed instance", exact: true})).toBeVisible();
            await expect(page.getByText("southmere-production-3")).toBeVisible();
            await expect(page.locator("tbody").getByText("Confirmed", {exact: true})).toBeVisible();
        },
    },
    {
        name: "volume-takeover",
        path: `${base}/retained-data?env=production`,
        overrides: RESTING,
        act: async page => {
            await page.getByRole("button", {name: `Use data of ${REMOVED}`}).click();
            await expect(page.getByText("The two volumes change places")).toBeVisible();
        },
    },
    {
        name: "volume-takeover-running",
        path: `${base}/retained-data?env=production`,
        act: async page => {
            await page.getByRole("button", {name: `Use data of ${REMOVED}`}).click();
            await expect(page.getByText("Stop the instance that should receive")).toBeVisible();
        },
    },
    {
        name: "files-volume",
        explorer: true,
        path: `${PEER}/files?volume=world`,
        act: async page => {
            await expect(page.getByRole("link", {name: "level.dat"})).toBeVisible();
            await expect(page.getByRole("columnheader", {name: "Source"})).toHaveCount(0);
        },
    },
    {
        name: "edit-workload-procedures",
        path: WORKLOAD,
        act: async page => {
            await editWorkload(page);

            const section = page.getByRole("region", {name: "Installation"});

            await expect(section).toContainText("as Game servers sets");
            await section.getByText("Change", {exact: true}).click();
            await section.getByLabel("Time limit").fill("30 h");
            await expect(section.getByText("up to 24 h")).toBeVisible();
            await section.scrollIntoViewIfNeeded();
        },
    },
    {
        name: "edit-workload-stop",
        path: WORKLOAD,
        act: async page => {
            await editWorkload(page);

            const section = page.getByRole("region", {name: "Stopping"});

            await section.getByText("Another signal").click();
            await section.getByLabel("Signal", {exact: true}).fill("SIGINT");
            await page.getByRole("region", {name: "Upgrade"}).scrollIntoViewIfNeeded();
        },
    },
    {
        name: "workload-template-remove",
        path: WORKLOAD,
        act: async page => {
            await expect(page.getByRole("link", {name: /Blockfield server v2/})).toBeVisible();
            await expect(page.getByRole("button", {name: "Remove template"})).toBeVisible();
            await page.getByText("Template", {exact: true}).scrollIntoViewIfNeeded();
        },
    },
    {
        name: "workload-template-pin",
        path: `${base}/scopes/${uuid("arena")}/configuration?env=production&item=workload:workload`,
        act: async page => {
            await page.getByRole("button", {name: "Use a template"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog).toBeVisible();
            await expect(dialog.getByLabel("Template", {exact: true})).toHaveValue(uuid("template/blockfield"));
            await expect(dialog.getByLabel("Version", {exact: true})).toHaveValue("3");
            await expect(dialog.getByText("Still needed: Server name, Remote console password")).toBeVisible();
            await expect(dialog.getByRole("button", {name: "Preview in a draft"})).toBeDisabled();
        },
    },
    {
        name: "instance-overview",
        path: PEER,
        act: async page => {
            await expect(page.getByRole("img", {name: /^Memory: 13 known points/})).toBeVisible();
            await expect(page.getByText("0 to 212", {exact: true})).toBeVisible();
            await expect(page.getByText("The application does not publish it.")).toBeVisible();
        },
    },
    {
        name: "instance-server-uuid",
        path: `${PEER}/settings/identity`,
        act: async page => {
            await page.getByRole("button", {name: "Change", exact: true}).click();
            await page.getByRole("dialog").getByLabel("Server UUID").fill("1f0c9a52-6f0e-4c0b-9a5e-2d7b1c3e4f50");
        },
    },
    {
        name: "instance-deviation",
        path: PEER,
        overrides: {[SESSION]: DEVIATING},
        act: async page => {
            await expect(page.getByText("Changed while disconnected")).toBeVisible();
            await expect(page.getByText("Runtime cannot do that here")).toBeVisible();
        },
    },
    {
        name: "operation-evidence",
        path: `${base}/operations/${reinstalled.id}`,
        overrides: {[`operations/${reinstalled.id}`]: SEVERED},
        act: async page => {
            const evidence = page.getByText("The machine finished the work after losing contact.");

            await expect(evidence).toBeVisible();
            await evidence.scrollIntoViewIfNeeded();
        },
    },
    {
        name: "instance-activity",
        path: `${PEER}/activity`,
        act: async page => {
            await narrowActivity(page, `instanceId=${SESSION.split("/")[1]}`);
            await page.getByRole("button", {name: "Filters", exact: true}).click();
            await expect(page.getByLabel("Environment", {exact: true})).toHaveCount(0);
        },
    },
    {
        name: "group-activity",
        path: `${WINTER}/activity`,
        overrides: MIXED,
        act: async page => {
            await expect(page.getByText("what it includes now")).toBeVisible();
            await narrowActivity(page, `groupId=${winter.id}`);
        },
    },
    {
        name: "group-activity-restricted",
        path: `${WINTER}/activity`,
        overrides: {...MIXED, me: principal(["config.read", "instance.read"])},
        act: async page => {
            await expect(page.getByText("You cannot read this activity")).toBeVisible();
            await expect(page.getByRole("link", {name: "Activity"})).toHaveCount(0);
        },
    },
    {name: "application-activity", path: `${base}/scopes/${north}/activity`},
    {
        name: "instance-hold",
        path: `${PEER}/settings/holds`,
        overrides: {
            holds: {items: [data.hold]},
            [`instances/${uuid("instance/north/production/1")}`]: data.heldInstance,
        },
        act: async page => {
            await expect(page.getByText("Investigating a corrupted world").first()).toBeVisible();

            await page.getByRole("button", {name: "Apply hold"}).click();
            await page.getByRole("dialog", {name: /^Hold /}).getByLabel("Expires (optional)").click();
            await expect(page.getByRole("combobox", {name: "Hour"})).toBeVisible();
        },
    },
    {
        name: "instance-resource-history",
        path: PEER,
        act: async (page, size) => {
            await page.getByRole("radio", {name: "6 hours", exact: true}).check({force: true});
            await expect(page.getByText(/the average of fifteen minutes/)).toBeVisible();

            if (size === "phone") {
                await page.getByRole("combobox", {name: "Summary"}).selectOption("max");
            } else {
                await page.getByRole("radio", {name: "Maximum"}).check({force: true});
            }

            await page.getByText("Show numbers").first().click();
            await expect(page.getByRole("table").first()).toContainText("1.41 cores");
        },
    },
    {
        name: "monitoring",
        path: `${base}/monitoring`,
        act: async page => {
            await expect(page.getByRole("heading", {name: "Health"})).toBeVisible();
            await expect(page.getByRole("heading", {name: "Needs attention"})).toBeVisible();
            await expect(page.getByText("Measurement out of date").first()).toBeVisible();
            await expect(page.getByText("Not measured").first()).toBeAttached();
            await expect(page.getByText(/, out of date/).first()).toBeVisible();
        },
    },
    {
        name: "monitoring-incomplete",
        path: `${base}/monitoring`,
        overrides: {"monitoring/overview": {...data.monitoring, incomplete: true}},
        act: page => expect(page.getByText(/Some instances that match/)).toBeVisible(),
    },
    {
        name: "monitoring-group",
        path: `${base}/scopes/${uuid("games")}/monitoring`,
        act: page => expect(page.getByRole("heading", {name: "Health"})).toBeVisible(),
    },
    {
        name: "instance-crashes",
        path: PEER,
        act: async page => {
            await page.getByText("Last output").first().click();
            await expect(page.getByText("is text here as well")).toBeVisible();
            await page.getByText("is text here as well").scrollIntoViewIfNeeded();
        },
    },
    {
        name: "instance-restricted",
        path: PEER,
        overrides: {
            me: principal(["config.read", "instance.read"]),
            [`${SESSION}/usage`]: {
                ...data.usage,
                current: {...data.usage.current, fresh: false, measuredAt: "2026-11-30T03:40:00Z", unknown: ["disk"]},
                points: [],
            },
            [`${SESSION}/crashes`]: {items: data.crashes.items.map(({output: _output, ...crash}) => crash)},
        },
        act: async page => {
            await expect(page.getByText("These values are out of date")).toBeVisible();
            await expect(page.getByText("permission to read its console")).toBeVisible();
            await expect(page.getByText("No output was recorded")).toBeHidden();
        },
    },
    {
        name: "instance-unmeasured",
        path: PEER,
        overrides: {
            [SESSION]: {...STOPPED, observed: {...STOPPED.observed, ports: []}},
            [`${SESSION}/usage`]: {
                ...data.usage,
                current: {fresh: false, unknown: ["cpu", "memory", "disk", "network"]},
                points: [],
            },
            [`${SESSION}/crashes`]: EMPTY,
            [`${SESSION}/metrics`]: EMPTY,
        },
        act: page => expect(page.getByText("Not measured").first()).toBeVisible(),
    },
    {
        name: "workload",
        path: WORKLOAD,
        act: async page => {
            await expect(page.getByText("12 GiB memory")).toContainText("from Northreach");
            await expect(page.getByText("Restarted up to 5 times")).toContainText("from Game servers");
        },
    },
    {name: "edit-workload", path: WORKLOAD, act: editWorkload},
    {
        name: "edit-workload-volumes",
        path: WORKLOAD,
        act: async (page, size) => {
            await editWorkload(page);
            await page.getByLabel("Memory", {exact: true}).fill("6 GiB");
            await expect(page.getByText("reserves 8 GiB")).toBeVisible();
            await page.getByRole("button", {name: "Add volume"}).click();
            await page.getByRole("group", {name: "Volume 3"}).getByLabel("Path").fill("/data/world/nether");
            await expect(page.getByText("already covers this path")).toBeVisible();
            await page.getByText("Limit restarts").click();
            await page.getByText("After a crash", {exact: true}).last().scrollIntoViewIfNeeded();

            // Only the form scrolls. The page has nothing below its own content, or it could move the editor away.
            const excess: number = await page.locator("main").evaluate(main => main.scrollHeight
                - Math.max(main.clientHeight, main.firstElementChild?.getBoundingClientRect().height ?? 0));

            expect(excess, "height below the page").toBeLessThanOrEqual(1);

            if (size === "desktop") {
                expect(await page.locator("main").evaluate(main => main.scrollTop), "scroll of the page").toBe(0);
            }
        },
    },
    {
        name: "edit-workload-panel",
        path: WORKLOAD,
        act: async page => {
            await editWorkload(page);
            await page.getByText("Panel compatibility", {exact: true}).last().click();
            await page.getByText("Panel compatibility", {exact: true}).last().scrollIntoViewIfNeeded();
        },
    },
    {
        name: "edit-workload-json",
        path: WORKLOAD,
        act: async page => {
            await editWorkload(page);
            await page.getByText("JSON", {exact: true}).click();
            await expect(page.locator(".cm-content")).toContainText("player-backups");
        },
    },
    {
        name: "transfers",
        path: `${base}/transfers`,
        act: async page => {
            await expect(page.getByText("region.tar")).toBeVisible();
            await expect(page.getByRole("progressbar")).not.toHaveCount(0);
        },
    },
    {
        name: "transfers-failed",
        path: `${base}/transfers`,
        act: async page => {
            await page.getByLabel("State").selectOption("failed");
            await expect(page.getByText("The file changed while it was read")).toBeVisible();
        },
    },
    {
        name: "transfers-cancel",
        path: `${base}/transfers`,
        act: async page => {
            await page.getByRole("button", {name: "Cancel region.tar"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {name: "transfers-empty", path: `${base}/transfers`, overrides: {transfers: EMPTY}},
    {name: "retained-data", path: `${base}/retained-data`},
    {
        name: "retained-data-deleting",
        path: `${base}/retained-data`,
        overrides: {
            operations: (address: URL) => ({
                items: data.erasures.filter(({state}) => state === address.searchParams.get("state")),
            }),
        },
        act: async page => {
            await expect(page.getByText("Deleting", {exact: true})).toBeVisible();
            await expect(page.getByText("Deletion failed")).toBeVisible();
        },
    },
    {
        name: "retained-data-empty",
        path: `${base}/retained-data`,
        overrides: {"retained-data": {items: [], moved: []}},
    },
    {
        name: "moved-data-preview",
        path: `${base}/retained-data?env=production`,
        act: async page => {
            await page.getByRole("heading", {name: "Automatic deletion of moved data"}).scrollIntoViewIfNeeded();
            await page.getByLabel("Days").fill("7");
            await page.getByRole("button", {name: /^(Turn on|Change)$/}).click();
            await expect(page.getByText(/data of 1 move is old enough/)).toBeVisible();
        },
    },
    {
        name: "moved-data-delete",
        path: `${base}/retained-data?env=production`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for moved northreach-production-2"}).click();
            await page.getByRole("menuitem", {name: "Delete data"}).click();
            await expect(page.getByRole("dialog")).toContainText("The move has not been accepted");
        },
    },
    {name: "instance-volumes", path: `${PEER}/settings/volumes`},
    {name: "instance-ports", path: `${PEER}/settings/ports`},
    {
        name: "instance-migrations",
        path: `${PEER}/settings`,
        act: async page => {
            await page.getByRole("heading", {name: "Machine"}).scrollIntoViewIfNeeded();
            await expect(page.getByText("Running there, waiting to be accepted")).toBeVisible();
            await expect(page.getByText("Generated source change")).toHaveCount(0);
        },
    },
    {
        name: "instance-relocate",
        path: `${PEER}/settings`,
        act: async page => {
            await page.getByRole("button", {name: "Move to another machine"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog).toContainText("Move northreach-production-1");
            await dialog.getByLabel("Machine").selectOption({label: "syd-01"});
            await expect(dialog.getByRole("button", {name: "Move", exact: true})).toBeEnabled();
        },
    },
    {
        name: "instance-clone",
        path: `${PEER}/settings`,
        act: async page => {
            await page.getByRole("button", {name: "Clone"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog).toContainText("Clone northreach-production-1");
            await expect(dialog.getByLabel("Name of the clone")).toHaveValue("northreach-production-1-clone");
        },
    },
    {
        name: "retained-data-delete",
        path: `${base}/retained-data?env=production`,
        act: async page => {
            await page.getByRole("button", {name: `Actions for ${REMOVED}`}).click();
            await page.getByRole("menuitem", {name: "Delete data"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog.getByRole("button", {name: "Delete data"})).toBeDisabled();
            await dialog.getByLabel("Name of the instance").fill(REMOVED);
            await expect(dialog.getByRole("button", {name: "Delete data"})).toBeEnabled();
        },
    },
    {name: "import-profiles", path: `${base}/settings/imports`},
    {name: "import-profiles-empty", path: `${base}/settings/imports`, overrides: {"import-profiles": EMPTY}},
    {
        name: "import-profile-new",
        path: `${base}/settings/imports`,
        act: async page => {
            await page.getByRole("button", {name: "Add import profile"}).click();
            await expect(page.getByRole("dialog").getByRole("button", {name: "Add import profile"})).toBeDisabled();
        },
    },
    {
        name: "import-profile-change",
        path: `${base}/settings/imports`,
        act: async page => {
            await openAction(page, "Actions for panel-backups", "Change");
            await page.getByLabel("Bucket").fill("other-backups");
            await expect(page.getByRole("dialog").getByText("Enter both credentials again")).toBeVisible();
        },
    },
    {
        name: "import-profile-test",
        path: `${base}/settings/imports`,
        act: async page => {
            await openAction(page, "Actions for panel-backups", "Test");
            await page.getByRole("button", {name: "Run test"}).click();
            await expect(page.getByText("The key lacks the permission s3:GetObject.")).toBeVisible();
        },
    },
    {
        name: "import-profile-delete",
        path: `${base}/settings/imports`,
        act: page => openAction(page, "Actions for panel-backups", "Delete"),
    },
    {name: "mirror", path: `${base}/settings/mirror`},
    {name: "mirror-empty", path: `${base}/settings/mirror`, overrides: {mirror: NO_MIRROR}},
    {name: "mirror-failing", path: `${base}/settings/mirror`, overrides: {mirror: failingMirror}},
    {name: "mirror-diverged", path: `${base}/settings/mirror`, overrides: {mirror: divergedMirror}},
    {name: "mirror-redirected", path: `${base}/settings/mirror`, overrides: {mirror: redirectedMirror}},
    {
        name: "mirror-host-keys",
        path: `${base}/settings/mirror`,
        overrides: {mirror: NO_MIRROR, "POST mirror/host-keys": {items: mirror.hostKeys}},
        act: async page => {
            await page.getByRole("button", {name: "Set up a mirror"}).click();
            await page.getByLabel("Repository address").fill(mirror.url);
            await page.getByRole("button", {name: "Scan host keys"}).click();
            await expect(page.getByText(mirror.hostKeys[0]!.fingerprint)).toBeVisible();
        },
    },
    {name: "mirror-recovery", path: `${base}/mirror-recoveries/${recovery.id}`},
    {name: "registries", path: `${base}/settings/registries`},
    {name: "registries-empty", path: `${base}/settings/registries`, overrides: {registries: EMPTY}},
    {
        name: "registry-new",
        path: `${base}/settings/registries`,
        act: async page => {
            await page.getByRole("button", {name: "Add registry"}).click();
            await page.getByLabel("Host").fill("https://ghcr.io/team");
            await expect(page.getByText("Enter only the host")).toBeVisible();
        },
    },
    {
        name: "registry-replace",
        path: `${base}/settings/registries`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for ghcr.io"}).click();
            await page.getByRole("menuitem", {name: "Replace credentials"}).click();
            await expect(page.getByLabel("User name")).toHaveValue("tidewater-deploy");
            await expect(page.getByLabel("Password or access token")).toHaveValue("");
        },
    },
    {
        name: "registry-delete",
        path: `${base}/settings/registries`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for ghcr.io"}).click();
            await page.getByRole("menuitem", {name: "Delete"}).click();
            await expect(page.getByText("Runtime forgets the credentials")).toBeVisible();
        },
    },
    {
        name: "console",
        path: `${PEER}/console`,
        act: page => expect(page.getByText("Autosave finished")).toBeVisible(),
    },
    {
        name: "console-paused",
        path: `${PEER}/console`,
        act: async page => {
            await expect(page.getByText("Autosave finished")).toBeVisible();
            await page.getByRole("button", {name: "Timestamps"}).click();
            await page.getByRole("log").evaluate(element => element.scrollBy({top: -160}));
            await expect(page.getByRole("button", {name: "Newest output"})).toBeVisible();

            await page.evaluate(event => window.pushConsole(event), encodeOutput({
                ...data.consoleOutput,
                lines: data.consoleOutput.lines.slice(-3).map((line, index) => ({...line, position: 370 + index})),
                next: 374,
            }));

            await expect(page.getByRole("button", {name: "3 lines below"})).toBeVisible();
        },
    },
    {
        name: "console-search",
        path: `${PEER}/console`,
        act: async page => {
            await page.getByLabel("Search the output").fill("market");
            await page.keyboard.press("Enter");
            await expect(page.getByText("4 lines or more")).toBeVisible();
        },
    },
    {
        name: "console-stopped",
        path: `${PEER}/console`,
        overrides: {[SESSION]: STOPPED},
        act: page => expect(page.getByText("The application is not running")).toBeVisible(),
    },
    {
        name: "console-unreachable",
        path: `${PEER}/console`,
        overrides: {[`${SESSION}/console/stream`]: refuse(503, "agent_unreachable", "The agent is not connected.")},
        act: page => expect(page.getByText("The agent is not connected")).toBeVisible(),
    },
    {
        name: "console-limited",
        path: `${PEER}/console`,
        overrides: {[`${SESSION}/console/stream`]: refuse(429, "session_limit", "Too many sessions are open.")},
        act: page => expect(page.getByText("Too many sessions are open")).toBeVisible(),
    },
    {
        name: "console-read-only",
        path: `${PEER}/console`,
        overrides: {me: principal(["config.read", "instance.read", "console.read"])},
        act: page => expect(page.getByText("does not allow you to send commands")).toBeVisible(),
    },
    {
        name: "console-forbidden",
        path: `${PEER}/console`,
        overrides: {me: principal(["config.read", "instance.read"])},
        act: page => expect(page.getByText("You cannot read this console")).toBeVisible(),
    },
    {
        name: "files",
        path: `${PEER}/files`,
        overrides: {
            [SESSION]: {
                ...PEER_INSTANCE,
                observed: {...PEER_INSTANCE.observed, drifted: ["config/server.yaml", "server.properties"]},
            },
        },
        act: async (page, size) => {
            await expect(page.getByRole("link", {name: size === "phone" ? "notes.txt" : "config/server.yaml"}).first())
                .toBeVisible();

            await expect(size === "phone"
                ? page.getByText("Contains edited files").first()
                : page.getByRole("treeitem", {name: "config"})).toContainText(/edited/i);
        },
    },
    {
        name: "files-protected",
        path: `${PEER}/files`,
        overrides: {
            [SESSION]: {...data.instances.find(item => SESSION.endsWith(item.id))!, permissions: [
                "config.read", "instance.read", "file.read", "file.write", "policy.manage",
            ]},
            [`${SESSION}/protected-paths`]: data.protectedPaths,
        },
        act: async (page, size) => {
            if (size === "phone") {
                await page.getByRole("button", {name: "View and more"}).click();
                await page.getByRole("menuitem", {name: "Protected paths"}).click();
            } else {
                await page.getByRole("button", {name: "Protected paths"}).click();
            }

            const panel = page.getByRole("dialog", {name: "Protected paths"});

            await expect(panel).toBeVisible();
            await expect(panel.getByText("secret/config.yml")).toBeVisible();
            await expect(panel.getByText("level.dat")).toBeVisible();
            await expect(panel.getByText("Template", {exact: true})).toBeVisible();
            await expect(panel.getByText("Policy", {exact: true})).toBeVisible();
            await expect(panel.getByLabel("Path to protect")).toBeVisible();
            await page.getByLabel("Path to protect").fill("private/notes.txt");
            await expect(panel.getByRole("button", {name: "Protect path"})).toBeEnabled();
            await expect(panel.getByRole("button", {name: "Remove protection for level.dat"})).toBeVisible();
        },
    },
    {
        name: "files-explorer",
        path: `${PEER}/files`,
        act: async (page, size) => {
            await explore(page, size);
            await expect(page.getByRole("searchbox", {name: "Filter by name"})).toBeVisible();
        },
    },
    {
        name: "files-configuration",
        path: `${PEER}/files?path=config&file=server.yaml`,
        act: async (page, size) => {
            await page.getByText("Configuration", {exact: true}).first().click();

            // A phone leaves the height to the open file.
            await expect(page.getByText(/Edits go to your draft/)).toBeVisible({visible: size !== "phone"});
            await expect(page.getByRole("heading", {level: 2, name: "server.yaml"})).toBeVisible();
        },
    },
    {
        name: "files-configuration-missing",
        path: `${PEER}/files?file=notes.txt&show=configuration`,
        act: async page => {
            await expect(page.getByText("This file isn’t in the configuration")).toBeVisible();
            await expect(page.getByRole("button", {name: "Add it with its live content"})).toBeVisible();
        },
    },
    {
        name: "files-missing",
        path: `${PEER}/files?file=gone.yaml`,
        overrides: {
            [`${SESSION}/files/text`]: refuse(404, "file_not_found", "The file does not exist."),
        },
        act: page => expect(page.getByRole("button", {name: "Look in the configuration"})).toBeVisible(),
    },
    {
        name: "files-selected",
        explorer: true,
        path: `${PEER}/files`,
        act: async page => {
            await page.getByRole("checkbox", {name: "Select notes.txt"}).check();
            await page.getByRole("checkbox", {name: "Select logs"}).check();
            await expect(page.getByText("2 entries selected")).toBeVisible();
        },
    },
    {
        name: "files-delete-managed",
        explorer: true,
        path: `${PEER}/files`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for server.properties"}).click();
            await page.getByRole("menuitem", {name: "Delete"}).click();
            await expect(page.getByText("This file comes from the configuration")).toBeVisible();
        },
    },
    {
        name: "files-upload",
        explorer: true,
        path: `${PEER}/files`,
        overrides: {
            [`POST ${SESSION}/files/transfers`]: {...data.transfers[0], id: "sent"},
            "transfers/sent": {...data.transfers[0], id: "sent", state: "succeeded"},
        },
        act: async page => {
            await expect(page.getByRole("link", {name: "notes.txt"})).toBeVisible();

            await page.getByLabel("Choose files to upload").setInputFiles([
                {name: "spawn.schem", mimeType: "application/octet-stream", buffer: Buffer.alloc(180_000)},
                {name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("Other notes")},
                {name: "server.properties", mimeType: "text/plain", buffer: Buffer.from("max-players=80")},
            ]);

            await expect(page.getByText("2 of 3 not uploaded")).toBeVisible();
        },
    },
    {
        name: "files-transfers",
        path: `${PEER}/files`,
        overrides: {
            transfers: {items: data.transfers.filter(({purpose}) => purpose === "download")},
            [`POST ${SESSION}/files/transfers`]: data.transfers[2],
            [`transfers/${data.transfers[2]?.id}`]: data.transfers[2],
        },
        act: async page => {
            await page.getByLabel("Choose files to upload").setInputFiles([
                {name: "season-4.tar.gz", mimeType: "application/gzip", buffer: Buffer.alloc(180_000)},
            ]);

            await expect(page.getByText("1 of 1 paused")).toBeVisible();
            await expect(page.getByRole("region", {name: "Downloads"})).toBeVisible();
            await expect(page.getByRole("button", {name: "Resume season-4.tar.gz"})).toBeHidden();

            await page.getByRole("button", {name: "Show uploads"}).click();
            await expect(page.getByRole("button", {name: "Resume season-4.tar.gz"})).toBeVisible();
        },
    },
    {
        name: "files-jobs",
        path: `${PEER}/files`,
        overrides: {"file-jobs": {items: data.fileJobs}},
        act: async page => {
            const jobs = page.getByRole("region", {name: "File jobs"});

            await expect(jobs.getByRole("status").first()).toContainText("3 file jobs are running");
            await jobs.getByRole("button", {name: "Show file jobs"}).click();

            await expect(jobs.getByRole("button", {name: "Cancel: Compress world into world-season-4.tar.gz"}))
                .toBeVisible();

            await expect(jobs.getByText("Cancels when the agent returns")).toBeVisible();
            await expect(jobs.getByText("Some entries are gone, and the rest is back in place.")).toBeVisible();
            await expect(jobs.getByText("Copy notes.txt to notes-copy.txt")).toBeHidden();

            await jobs.getByRole("button", {name: "Show earlier file jobs"}).click();
            await expect(jobs.getByText("Copy notes.txt to notes-copy.txt")).toBeVisible();
        },
    },
    {
        name: "files-copy",
        explorer: true,
        path: `${PEER}/files`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for notes.txt"}).click();
            await page.getByRole("menuitem", {name: "Make a copy"}).click();

            const dialog = page.getByRole("dialog");

            await dialog.getByLabel("Name").fill("notes-copy.txt");
            await expect(dialog.getByText("Links are never followed")).toBeVisible();
        },
    },
    {
        name: "files-fetch",
        path: `${PEER}/files`,
        act: async page => {
            await page.getByRole("button", {name: "Add", exact: true}).click();
            await page.getByRole("menuitem", {name: "Fetch from URL"}).click();

            const dialog = page.getByRole("dialog");

            await dialog.getByLabel("Address").fill("https://example.com/server.jar");
            await dialog.getByLabel("File name").fill("server.jar");
            await expect(dialog.getByText("Local, private, and reserved network addresses are refused")).toBeVisible();
        },
    },
    {
        name: "files-mode",
        explorer: true,
        path: `${PEER}/files`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for notes.txt"}).click();
            await page.getByRole("menuitem", {name: "Change mode"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog.getByLabel("Mode")).toHaveValue("644");
            await dialog.getByLabel("Mode").fill("600");
            await expect(dialog.getByText("Currently 644")).toBeVisible();
        },
    },
    {
        name: "files-search",
        path: `${PEER}/files`,
        act: async page => {
            await page.getByRole("button", {name: "Search files"}).click();

            const panel = page.getByRole("region", {name: "Search files"});

            await panel.getByLabel("Content contains").fill("lamp");
            await panel.getByRole("button", {name: "Search", exact: true}).click();

            const results = page.getByRole("region", {name: "Search results"});

            await expect(results.getByRole("link", {name: /notes\.txt/})).toBeVisible();
            await expect(results.getByText("Ask Jonas about the market feed.")).toBeVisible();
            await expect(results.getByRole("status")).toContainText("2 matches in 7 entries");
        },
    },
    {
        name: "files-search-advanced",
        path: `${PEER}/files`,
        overrides: {"me/file-search": savedSearch},
        act: async page => {
            await page.getByRole("button", {name: "Search files"}).click();

            const panel = page.getByRole("region", {name: "Search files"});

            await panel.getByText("Advanced search options").click();

            await expect(panel.getByLabel("Content is a regular expression")).toBeChecked();
            await expect(panel.getByLabel("Files and folders examined")).toHaveValue("20000");

            await panel.getByLabel("Seconds").fill("31");

            await expect(panel.getByText("Enter at least 1 and at most 30.")).toBeVisible();
            await expect(panel.getByRole("button", {name: "Save as my defaults"})).toBeDisabled();
        },
    },
    {
        name: "files-search-limited",
        path: `${PEER}/files`,
        overrides: {"me/file-search": savedSearch, [`${SESSION}/files/search`]: searchResult},
        act: async page => {
            await page.getByRole("button", {name: "Search files"}).click();

            const panel = page.getByRole("region", {name: "Search files"});

            await panel.getByLabel("Content matches").fill("WARN.*took \\d{3} ms");
            await panel.getByRole("button", {name: "Search", exact: true}).click();

            await expect(panel.getByText("This search is incomplete")).toBeVisible();
            await expect(panel.getByText("Further lines match.")).toBeVisible();
        },
    },
    {
        name: "files-empty",
        path: `${PEER}/files?path=empty`,
        act: page => expect(page.getByText("This folder is empty")).toBeVisible(),
    },
    {
        name: "file-editor",
        path: `${PEER}/files?file=notes.txt`,
        act: async page => {
            await page.locator(".cm-content").click();
            await page.keyboard.type("First: ");
            await expect(page.getByText("Unsaved changes")).toBeVisible();
        },
    },
    {
        name: "file-managed",
        path: `${PEER}/files?file=server.properties`,
        act: page => expect(page.getByRole("button", {name: "Edit on this instance"})).toBeVisible(),
    },
    {
        name: "file-secret",
        path: `${PEER}/files?file=credentials.yaml`,
        act: page => expect(page.getByRole("button", {name: "Show the content"})).toBeVisible(),
    },
    {
        name: "file-conflict",
        path: `${PEER}/files?file=notes.txt`,
        overrides: {
            [`PUT ${SESSION}/files/text`]: refuse(409, "file_changed", "The file has changed."),
        },
        act: async page => {
            await expect(page.locator(".cm-content")).toBeVisible();

            await page.route("**/files/text?path=notes.txt", route => route.fulfill({
                json: data.fileText("notes.txt", data.texts["notes.txt"]!.replace("after the next restart", "today")),
            }));

            await editNotes(page);
            await expect(page.getByText("This file changed while you were editing it")).toBeVisible();
            await expect(page.locator(".cm-content")).toContainText("Order more lamp oil.");
        },
    },
    {name: "setup", path: "/setup", overrides: {setup: {required: true}}},
    {name: "sign-in", path: "/sign-in"},
    {
        name: "sign-in-refused",
        path: "/sign-in",
        overrides: {"POST sessions": refuse(401, "invalid_credentials", "The email address or password is wrong.")},
        act: async page => {
            await page.getByLabel("Email address").fill("mira@tidewater.example");
            await page.getByLabel("Password").fill("not the password");
            await page.getByRole("button", {name: "Sign in"}).click();
            await expect(page.getByRole("alert")).toBeVisible();
        },
    },
    {
        name: "sign-in-second-factor",
        path: "/sign-in",
        overrides: {"POST sessions": new Status(202, data.challenge)},
        act: async page => {
            await page.getByLabel("Email address").fill("mira@tidewater.example");
            await page.getByLabel("Password").fill("correct horse battery");
            await page.getByRole("button", {name: "Sign in"}).click();
            await page.getByRole("button", {name: "Use an authenticator app"}).click();
            await expect(page.getByLabel("Code from your authenticator app")).toBeFocused();
        },
    },
    {
        name: "sign-in-returning",
        path: "/sign-in?next=/tidewater/agents",
        overrides: {
            me: refuse(401, "unauthenticated", "Sign in first."),
            "POST sign-ins": new Status(201, {url: "/sign-in"}),
            "GET sessions/challenge": data.challenge,
        },
        act: async page => {
            await page.getByRole("button", {name: "Continue with Tidewater Directory"}).click();
            await expect(page.getByRole("heading", {name: "Confirm it is you"})).toBeVisible();
        },
    },
    {name: "sign-in-provider-failed", path: "/sign-in?error=account_link_required"},
    {name: "reset", path: "/-/reset"},
    {name: "account-outside", path: "/-/account"},
    {
        name: "account-add-ssh-key",
        path: "/-/account",
        act: async page => {
            await page.getByRole("button", {name: "Add SSH key"}).click();
            await expect(page.getByRole("dialog", {name: "Add SSH key"})).toBeVisible();
            await expect(page.getByLabel("Public key")).toBeVisible();
        },
    },
    {
        name: "account-stale",
        path: "/-/account?error=identity_linked",
        overrides: {"me/security": {...data.security, fresh: false}},
    },
    {name: "welcome", path: "/", overrides: {me: {...principal(), workspaces: []}}},
    {name: "overview", path: base},
    {name: "overview-production", path: `${base}?env=production`},
    {name: "overview-fresh", path: base, overrides: FRESH},
    {
        name: "overview-unreachable",
        path: base,
        overrides: {instances: refuse(503, "unreachable", "The server is stopping.")},
    },
    {name: "no-access", path: base, overrides: {scopes: EMPTY}},
    {name: "group", path: `${base}/scopes/${uuid("games")}/state`},
    {name: "application", path: `${base}/scopes/${north}/state`},
    {name: "application-production", path: `${base}/scopes/${north}/state?env=production`},
    {name: "configuration", path: `${base}/scopes/${north}/configuration?env=production`},
    {
        name: "configuration-invalid",
        path: WORKLOAD,
        overrides: {
            [`applications/${north}/effective`]: new Status(422, {
                error: {
                    code: "invalid_workload",
                    message: "The configuration cannot be resolved. The details list every violation.",
                    details: {
                        violations: [
                            {
                                code: "invalid_workload",
                                path: "workload",
                                message: "Invalid workload: volumes.0.path is unknown.",
                            },
                            {
                                code: "variable_undefined",
                                path: "server-name",
                                message: "No entry defines this variable.",
                            },
                        ],
                    },
                },
            }),
        },
        act: async page => {
            await expect(page.getByText("volumes.0.path is unknown")).toBeVisible();
            await expect(page.getByText("The details list every violation")).toHaveCount(0);
        },
    },
    {name: "configuration-all", path: `${base}/scopes/${north}/configuration`, working: true},
    {
        name: "configuration-switch",
        path: `${base}/scopes/${north}/configuration?env=production`,
        act: async page => {
            await page.getByRole("button", {name: /open another application or group/}).click();
            await expect(page.getByRole("tree", {name: "Applications"})).toBeVisible();
        },
    },
    {
        name: "configuration-file",
        path: `${base}/scopes/${north}/configuration?env=production&item=file:config/server.yaml`,
        working: true,
    },
    {
        name: "configuration-tree",
        path: `${base}/scopes/${north}/configuration?env=production`,
        act: async (page, size) => {
            if (size === "phone") {
                await page.getByRole("button", {name: "Show project tree"}).click();
            }

            const tree = page.getByRole("tree", {name: "Configuration"});

            await tree.getByRole("treeitem", {name: "config"}).click();
            await tree.getByRole("treeitem", {name: "Variables"}).click();
            await expect(tree.getByRole("treeitem", {name: /DATABASE_PASSWORD/})).toBeVisible();
        },
    },
    {
        name: "configuration-explorer",
        path: `${base}/scopes/${north}/configuration?env=production`,
        act: async (page, size) => {
            await explore(page, size);
            await page.getByRole("link", {name: "Variables"}).click();
            await expect(page.getByRole("link", {name: "DATABASE_PASSWORD"})).toBeVisible();

            const box = await page.getByRole("button", {name: "Add", exact: true}).boundingBox();
            const right: number = (box?.x ?? Infinity) + (box?.width ?? 0);

            expect(right, "right edge of the button").toBeLessThanOrEqual(page.viewportSize()?.width ?? 0);
        },
    },
    {name: "configuration-group", path: `${base}/scopes/${uuid("survival")}/configuration`},
    {name: "releases", path: `${base}/scopes/${north}/releases?env=production`},
    {name: "release", path: `${base}/releases/${uuid("release/north/production/48")}`},
    {
        name: "deploy",
        path: `${base}/scopes/${north}/state?env=production`,
        act: async page => {
            await page.getByRole("button", {name: "Deploy to Production"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "deploy-draft",
        path: `${base}/scopes/${north}/state?env=production`,
        working: true,
        act: async page => {
            await page.getByRole("button", {name: "Deploy to Production"}).click();

            const dialog = page.getByRole("dialog");

            await expect(dialog.getByText("3 draft changes are not included")).toBeVisible();

            await expect(dialog.getByRole("link", {name: "Review and publish the draft"}))
                .toHaveAttribute("href", new RegExp(`/drafts/${uuid("draft")}`));
        },
    },
    {
        name: "deploy-hooks",
        path: `${base}/scopes/${north}/state?env=production`,
        overrides: RULED,
        act: async page => {
            await page.getByRole("button", {name: "Deploy to Production"}).click();

            const dialog = page.getByRole("dialog");

            await dialog.getByLabel("Apply while the application runs").check();
            await dialog.getByLabel("Change hooks").selectOption("deferred");
            await dialog.getByRole("button", {name: "Deploy"}).scrollIntoViewIfNeeded();
        },
    },
    {
        name: "instance-hooks",
        path: PEER,
        overrides: {[SESSION]: WAITING},
        act: async page => {
            await page.getByRole("region", {name: "Waiting hooks"}).or(page.getByText("Waiting hooks")).first()
                .scrollIntoViewIfNeeded();

            await expect(page.getByRole("button", {name: "Run hooks"})).toBeVisible();
        },
    },
    {
        name: "instance-run-hooks",
        path: PEER,
        overrides: {[SESSION]: WAITING},
        act: async page => {
            await page.getByRole("button", {name: "Run hooks"}).click();

            const dialog = page.getByRole("dialog");

            await dialog.getByLabel("Hooks to run").selectOption("named");
            await dialog.getByLabel("Hook names").fill("tide, permissions");
        },
    },
    {
        name: "operation-hooks",
        path: `${base}/operations/${reinstalled.id}`,
        overrides: {[`operations/${reinstalled.id}`]: HOOKED},
        act: page => expect(page.getByRole("heading", {name: "Change hooks"})).toBeVisible(),
    },
    {name: "changes", path: `${base}/changes`, working: true},
    {name: "draft", path: `${base}/drafts/${uuid("draft")}`, working: true},
    {name: "revision", path: `${base}/revisions/48`},
    {name: "deployments", path: `${base}/deployments`},
    {name: "deployment", path: `${base}/deployments/${uuid("deployment/north")}`},
    {name: "restart-failed", path: `${base}/deployments/${uuid("deployment/restart")}`},
    {
        name: "instances-chosen",
        path: `${base}/instances?env=production`,
        act: async page => {
            await page.getByRole("checkbox", {name: "Select all"}).check();
            await page.getByRole("button", {name: "Restart", exact: true}).click();
            await expect(page.getByRole("dialog", {name: /^Restart \d+ instances/})).toBeVisible();
        },
    },
    {
        name: "deployment-failed",
        path: `${base}/deployments/${uuid("deployment/arena")}`,
        act: async page => {
            await expect(page.getByRole("button", {name: "Deploy again"})).toBeVisible();
            await expect(page.getByRole("link", {name: "Open console"}).first()).toBeVisible();
        },
    },
    {name: "operation", path: `${base}/operations/${uuid("operation/2")}`},
    ...CREATE_SCREENS,
    ...FLEET_SCREENS,
    ...BUSY_SCREENS,
    {name: "instances", path: `${base}/instances`},
    {name: "agents", path: `${base}/agents`},
    {name: "agents-empty", path: `${base}/agents`, overrides: FRESH},
    {
        name: "agent-enrolment",
        path: `${base}/agents`,
        overrides: {
            "POST enrolments": {
                enrolment: {
                    id: uuid("enrolment"),
                    createdAt: "2026-11-30T04:20:00Z",
                    expiresAt: "2026-11-30T05:20:00Z",
                },
                token: "rte_EXAMPLE_ONLY_9f2c",
                serverUrl: "http://127.0.0.1:4173",
            },
        },
        act: async page => {
            await page.getByRole("button", {name: "Add a machine"}).click();
            await page.getByRole("button", {name: "Create setup token"}).click();
            await expect(page.getByText("Run this on the machine")).toBeVisible();
        },
    },
    {name: "agent", path: `${base}/agents/${uuid("syd-02")}`},
    {
        name: "agent-details",
        path: `${base}/agents`,
        act: async page => {
            await page.getByRole("link", {name: "syd-02", exact: true}).click();
            await expect(page.getByRole("heading", {name: "Instances on this machine"})).toBeVisible();
        },
    },
    {name: "secrets", path: `${base}/secrets`},
    {
        name: "secret",
        path: `${base}/secrets`,
        act: async page => {
            await page.getByRole("button", {name: "northreach-database", exact: true}).click();
            await expect(detailsOf(page).getByText("v3")).toBeVisible();
        },
    },
    {name: "assets", path: `${base}/assets`},
    {name: "assets-empty", path: `${base}/assets`, overrides: {assets: EMPTY}},
    {name: "backups", path: `${base}/backups`},
    {
        name: "backups-of-instance",
        path: `${base}/backups?item=${uuid("instance/north/production/1")}`,
        act: page => expect(page.getByRole("button", {name: "Show all instances"})).toBeVisible(),
    },
    {
        name: "backup-details",
        path: `${base}/backups`,
        act: async page => {
            await page.getByRole("row", {name: /After plugin change/}).getByRole("button").first().click();
            await expect(detailsOf(page).getByText("Protected", {exact: true})).toBeVisible();
        },
    },
    {
        name: "backups-empty",
        path: `${base}/backups`,
        overrides: {
            backups: EMPTY,
            "backup-policies": EMPTY,
            restores: EMPTY,
            "backup-batches": EMPTY,
            "backups/summary": {
                instances: 8, covered: 0, withoutBackup: 8, available: 0, failed: 0, inProgress: 0, protected: 0,
                storageBytes: 0,
            },
        },
    },
    {
        name: "backups-restore-dialog",
        path: `${base}/backups`,
        act: async page => {
            await page.getByRole("button", {name: "Restore", exact: true}).first().click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "backups-undo-dialog",
        path: `${base}/backups`,
        act: async page => {
            await page.getByText("Restores").click();
            await page.getByRole("button", {name: "Undo", exact: true}).first().click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "backups-kept-dialog",
        path: `${base}/backups`,
        act: async page => {
            await page.getByText("Restores").click();
            await page.getByRole("button", {name: "Delete kept data"}).first().click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "backups-delete-dialog",
        path: `${base}/backups`,
        act: async page => {
            await page.getByRole("row", {name: /After plugin change/})
                .getByRole("button", {name: /^Actions for/}).click();

            await page.getByRole("menuitem", {name: "Delete"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "backups-policy-form",
        path: `${base}/backups`,
        act: async page => {
            await page.getByText("Policies", {exact: true}).click();
            await page.getByRole("button", {name: "New policy"}).click();
            await expect(page.getByLabel("Name", {exact: true}).last()).toBeVisible();
        },
    },
    {
        name: "backups-schedule-dialog",
        path: `${base}/backups`,
        act: async page => {
            await page.getByText("Policies", {exact: true}).click();
            await expect(page.getByText("0 3 * * *")).toBeVisible();
            await page.getByRole("button", {name: "Schedule"}).first().click();
            await expect(page.getByRole("dialog").getByLabel("Cron expression")).toHaveValue("0 3 * * *");
            await page.getByRole("dialog").getByLabel("Repeats").selectOption("0 * * * *");
            await expect(page.getByRole("dialog").getByLabel("Cron expression")).toHaveValue("0 * * * *");
        },
    },
    {
        name: "backups-import-form",
        path: `${base}/backups`,
        act: async page => {
            await page.getByRole("button", {name: "Import panel backup"}).click();
            await expect(page.getByLabel("Archive key")).toBeVisible();
            await page.getByLabel("Import source").selectOption("panel-backups");
        },
    },
    {
        name: "backups-handover-dialog",
        path: `${base}/backups`,
        act: async page => {
            await page.getByRole("row", {name: /Before migration/}).getByRole("button", {name: /^Actions for/}).click();
            await page.getByRole("menuitem", {name: "Hand over to Runtime"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "asset",
        path: `${base}/assets`,
        act: async page => {
            await page.getByRole("button", {name: "claims.jar", exact: true}).click();
            await expect(detailsOf(page).getByText("v3")).toBeVisible();
        },
    },
    {
        name: "asset-verification",
        path: `${base}/assets`,
        overrides: {
            [`assets/${uuid("asset/claims")}/versions`]: {items: [
                {...assetVersions[0]!, available: false, verification: "declared", verified: 2_100_000},
                {
                    ...assetVersions[1]!, available: false, verification: "failed", failure: "digest_mismatch",
                },
                assetVersions[2]!,
            ]},
        },
        act: async page => {
            await page.getByRole("button", {name: "claims.jar", exact: true}).click();
            await expect(detailsOf(page).getByText("Failed verification")).toBeVisible();
        },
    },
    {name: "asset-credentials", path: `${base}/assets`, overrides: EXAMINED, act: openHeld},
    {
        name: "asset-credentials-allow",
        path: `${base}/assets`,
        overrides: EXAMINED,
        act: async page => {
            await openHeld(page);
            await page.getByRole("button", {name: "Review credentials in v3"}).click();
            await expect(page.getByRole("dialog").getByText("bot-token, line 3")).toBeVisible();
        },
    },
    {
        name: "draft-credentials",
        path: `${base}/drafts/${uuid("draft")}`,
        overrides: DETECTED,
        act: page => expect(page.getByRole("button", {name: "Decide about plugins/claims.json"})).toBeVisible(),
    },
    {
        name: "credentials-decision",
        path: `${base}/drafts/${uuid("draft")}`,
        overrides: DETECTED,
        act: async page => {
            await decideCredentials(page);
            await expect(page.getByRole("dialog").getByRole("button", {name: "Save"})).toBeDisabled();
            await page.getByRole("dialog").getByText("Keep readable", {exact: true}).last().click();
            await expect(page.getByRole("dialog")).toContainText("the history keeps it permanently");
        },
    },
    {
        name: "draft-verification",
        path: `${base}/drafts/${uuid("draft")}`,
        overrides: {
            [`drafts/${uuid("draft")}/preview`]: {
                ...preview,
                conflicts: [],
                violations: [],
                pendingAssets: [{id: uuid("asset/claims"), name: "claims.jar", version: 3, verification: "declared"}],
            },
        },
        act: page => expect(page.getByText("Finishing an upload")).toBeVisible(),
    },
    {
        name: "asset-upload",
        path: `${base}/assets`,
        overrides: {
            "POST uploads": refuse(409, "asset_storage_missing", "This installation has no asset storage."),
        },
        act: async page => {
            await page.getByRole("button", {name: "Upload asset"}).click();

            await page.getByLabel("File").setInputFiles({
                name: "Shop plugin.jar",
                mimeType: "application/java-archive",
                buffer: Buffer.alloc(9_000_000, 1),
            });

            await expect(page.getByLabel("Name")).toHaveValue("Shop-plugin.jar");
            await page.getByRole("button", {name: "Upload", exact: true}).click();
            await expect(page.getByRole("alert")).toContainText("no asset storage");
        },
    },
    {
        name: "configuration-asset",
        path: `${base}/scopes/${north}/configuration?env=production&item=file:plugins/claims.jar`,
        act: page => expect(page.getByText(/version 2/)).toBeVisible(),
    },
    {
        name: "edit-asset",
        path: `${base}/scopes/${north}/configuration?env=production`,
        act: async page => {
            await page.getByRole("button", {name: "Add", exact: true}).click();
            await page.getByRole("menuitem", {name: "Asset"}).click();
            await page.getByRole("textbox", {name: "Path"}).fill("plugins/shop.jar");
            await page.getByRole("button", {name: "Continue"}).click();
            await page.getByLabel("Asset", {exact: true}).selectOption({index: 1});
            await expect(page.getByLabel("Version")).toHaveValue("3");
        },
    },
    {name: "activity", path: `${base}/activity`},
    {
        name: "activity-forbidden",
        path: `${base}/activity`,
        overrides: {audit: refuse(403, "forbidden", "Not allowed.")},
    },
    {name: "environments", path: `${base}/settings/environments`},
    {name: "settings-missing", path: `${base}/settings/nowhere`},
    {
        name: "settings-denied",
        path: `${base}/settings/users`,
        overrides: {me: {...principal(), user: {...principal().user, administrator: false}}},
    },
    {
        name: "archive",
        path: `${base}/settings/archive`,
        overrides: ARCHIVED,
    },
    {
        name: "archive-scope",
        path: ARENA,
        act: async page => {
            await openAction(page, "More for Arena", "Archive");
            await page.getByLabel("Retire all instances").check();
        },
    },
    {
        name: "archive-restore",
        path: `${base}/settings/archive`,
        overrides: {
            ...ARCHIVED,
            [`scopes/${uuid("seasonal")}/archive`]: {
                groups: 1,
                applications: 1,
                instances: 0,
                violations: [{
                    code: "variable_undefined",
                    message: "The variable `region` is not defined.",
                    applicationId: uuid("harvest"),
                    introduced: true,
                }],
            },
        },
        act: async page => {
            await page.getByRole("button", {name: "Actions for Seasonal"}).click();
            await page.getByRole("menuitem", {name: "Restore"}).click();
            await page.getByLabel("Restore it anyway").check();
        },
    },
    {
        name: "archive-delete",
        path: `${base}/settings/archive`,
        overrides: ARCHIVED,
        act: async page => {
            await page.getByRole("button", {name: "Actions for Seasonal"}).click();
            await page.getByRole("menuitem", {name: "Delete"}).click();
            await page.getByLabel("Confirm the path").fill("/games/seasonal");
        },
    },
    {name: "archive-empty", path: `${base}/settings/archive`},
    {name: "quotas", path: `${base}/settings/quotas`},
    {
        name: "quota-new",
        path: `${base}/settings/quotas`,
        act: async page => {
            await page.getByRole("button", {name: "New quota"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "quota-approval",
        path: `${base}/settings/quotas`,
        overrides: {
            [`DELETE quotas/${uuid("quota/groups")}`]: refuse(403, "approval_required", "A policy requires approval."),
        },
        act: async page => {
            await page.getByRole("button", {name: "Actions for Groups quota"}).click();
            await page.getByRole("menuitem", {name: "Delete"}).click();
            await page.getByRole("button", {name: "Remove quota"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {name: "members", path: `${base}/settings/members`},
    {name: "tokens", path: `${base}/settings/tokens`},
    {name: "workspace", path: `${base}/settings/workspace`},
    {name: "account", path: `${base}/settings/account`},
    {
        name: "account-add-app",
        path: `${base}/settings/account`,
        overrides: {
            "POST me/second-factors": new Status(201, {
                id: uuid("next"),
                secret: "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP",
                uri: "otpauth://totp/Runtime:mira@tidewater.example?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=Runtime",
            }),
        },
        act: async page => {
            await page.getByRole("button", {name: "Add authenticator app"}).click();
            await page.getByRole("button", {name: "Continue"}).click();
            await expect(page.getByRole("img", {name: /QR code/})).toBeVisible();
        },
    },
    {
        name: "account-new-codes",
        path: `${base}/settings/account`,
        overrides: {
            "POST me/recovery-codes": {
                codes: Array.from({length: 10}, (_, index) => `ab${index}d-efgh-jkmn-pqrs`),
            },
        },
        act: async page => {
            await page.getByRole("button", {name: "Replace recovery codes"}).click();
            await page.getByRole("button", {name: "Replace codes"}).click();
            await expect(page.getByRole("button", {name: "I saved them"})).toBeVisible();
        },
    },
    {name: "roles", path: `${base}/settings/roles`},
    {
        name: "role-warning",
        path: `${base}/settings/roles`,
        act: async page => {
            await page.getByRole("button", {name: "New role"}).click();
            await page.getByLabel("Edit drafts").check();
            await expect(page.getByText(/startup commands can expose/)).toBeVisible();
        },
    },
    {
        name: "role-edit",
        path: `${base}/settings/roles`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for Release manager"}).click();
            await page.getByRole("menuitem", {name: "Edit"}).click();
            await expect(page.getByLabel("Deploy and roll back")).toBeChecked();
        },
    },
    {
        name: "token-new",
        path: `${base}/settings/tokens`,
        act: async page => {
            await page.getByRole("button", {name: "New token"}).click();
            await expect(page.getByLabel("Allowed addresses (optional)")).toBeVisible();
        },
    },
    {
        name: "edit-patch",
        path: `${base}/scopes/${north}/configuration?env=production&item=file:config/server.yaml`,
        working: true,
        act: async page => {
            await page.getByRole("button", {name: "Edit"}).first().click();
            await expect(page.getByRole("button", {name: "Save to draft"}).first()).toBeVisible();

            await expect(page.getByLabel("Condition 1", {exact: true}))
                .toHaveAccessibleDescription(/Applies whatever the file holds|With any other value|With a value/);
        },
    },
    {
        name: "edit-file",
        path: `${base}/scopes/${uuid("survival")}/configuration?item=file:config/server.yaml`,
        act: async page => {
            await page.getByRole("button", {name: "Edit"}).first().click();
            await expect(page.locator(".cm-content")).toBeVisible();
        },
    },
    {
        name: "edit-variable",
        path: `${base}/scopes/${north}/configuration?env=production&item=variable:DATABASE_PASSWORD`,
        act: async page => {
            await page.getByRole("button", {name: "Edit"}).first().click();
            await expect(page.getByRole("button", {name: "Save to draft"}).first()).toBeVisible();
        },
    },
    {
        name: "variable-exposure",
        path: `${base}/scopes/${north}/configuration?env=production&item=variable:DATABASE_PASSWORD`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for Northreach in Production"}).click();
            await page.getByRole("menuitem", {name: "Turn into plaintext"}).click();
            await expect(page.getByRole("button", {name: "Expose 1 variable"})).toBeEnabled();
        },
    },
    {
        name: "variable-menu",
        path: `${base}/scopes/${north}/configuration?env=production&item=variable:DATABASE_PASSWORD`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for Northreach in Production"}).click();
            await expect(page.getByRole("menuitem", {name: "Turn into plaintext"})).toBeVisible();
        },
    },
    {
        name: "variable-chooser",
        path: `${base}/scopes/${uuid("root")}/configuration`,
        act: async (page, size) => {
            await convertVariables(page, size);
            await page.getByLabel("Select all").check();
            await expect(page.getByRole("button", {name: "Protect 2"})).toBeEnabled();
        },
    },
    {
        name: "variable-protection",
        path: `${base}/scopes/${uuid("root")}/configuration`,
        overrides: {"variables/conversions/preview": data.shielding},
        act: async (page, size) => {
            await convertVariables(page, size);
            await page.getByLabel("Select all").check();
            await page.getByRole("button", {name: "Protect 2"}).click();
            await expect(page.getByRole("button", {name: "Protect 2 variables"})).toBeEnabled();
        },
    },
    {
        name: "variable-protected",
        path: `${base}/scopes/${uuid("root")}/configuration`,
        overrides: {"variables/conversions/preview": data.shielding},
        act: async (page, size) => {
            await convertVariables(page, size);
            await page.getByLabel("Select all").check();
            await page.getByRole("button", {name: "Protect 2"}).click();
            await page.getByRole("button", {name: "Protect 2 variables"}).click();
            await expect(page.getByText("Older copies are still readable")).toBeVisible();
        },
    },
    {
        name: "variable-blocked",
        path: `${base}/secrets`,
        overrides: {
            "variables/conversions/preview": {
                to: "plaintext",
                baseRevision: 48,
                violations: [],
                items: data.exposure.items.map(item => ({
                    ...item,
                    blockers: [{code: "already_drafted", message: "Your draft already changes this variable."}],
                })),
            },
        },
        act: async page => {
            await page.getByRole("button", {name: "Actions for northreach-database"}).click();
            await page.getByRole("menuitem", {name: "Turn into plaintext"}).click();
            await expect(page.getByText("Your draft already changes this variable.")).toBeVisible();
            await expect(page.getByRole("button", {name: "Expose 1 variable"})).toBeDisabled();
        },
    },
    {
        name: "variable-exposure-governed",
        path: `${base}/scopes/${north}/configuration?env=production&item=variable:DATABASE_PASSWORD`,
        overrides: {...GOVERNED, "POST variables/conversions": NEEDS_APPROVAL},
        act: async page => {
            await page.getByRole("button", {name: "Actions for Northreach in Production"}).click();
            await page.getByRole("menuitem", {name: "Turn into plaintext"}).click();
            await page.getByRole("button", {name: "Expose 1 variable"}).click();
            await expect(page.getByText("A policy asks for approval here.")).toBeVisible();
        },
    },
    {
        name: "draft-exposure",
        path: `${base}/drafts/${uuid("draft")}`,
        overrides: {
            [`drafts/${uuid("draft")}/changes`]: {items: [{
                ...changes[1]!,
                entryId: data.exposure.items[0]!.entryId,
                kind: "variable",
                path: "DATABASE_PASSWORD",
                environmentId: uuid("production"),
                variable: {secret: data.exposure.items[0]!.secret},
                conversion: "plaintext",
            }]},
        },
    },
    {
        name: "draft-conflict",
        path: `${base}/drafts/${uuid("draft")}`,
        overrides: {
            [`drafts/${uuid("draft")}/preview`]: {
                ...preview,
                conflicts: [{
                    changeId: changes[0]!.id,
                    entryId: changes[0]!.entryId,
                    path: "config/server.yaml",
                    revision: 49,
                }],
                violations: [{
                    introduced: true,
                    code: "secret_missing",
                    message: "The variable SESSION_KEY refers to a secret that does not exist.",
                    applicationId: north,
                    environmentId: uuid("production"),
                }],
            },
        },
    },
    {
        name: "target",
        path: `${base}/scopes/${north}/state?env=production`,
        act: async page => {
            await page.getByRole("button", {name: "Change", exact: true}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "secret-new",
        path: `${base}/secrets`,
        act: async page => {
            await page.getByRole("button", {name: "New secret"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "navigation",
        path: base,
        act: async (page, size) => {
            if (size === "phone") {
                await page.getByRole("button", {name: "Show sidebar"}).click();
                await expect(page.getByRole("dialog")).toBeVisible();
            } else {
                await page.getByRole("button", {name: "Switch workspace"}).click();
                await expect(page.getByRole("menu")).toBeVisible();
            }
        },
    },
    {
        name: "palette",
        path: base,
        act: async page => {
            await page.keyboard.press("Control+k");
            await page.keyboard.type("nor");
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {name: "changes-governed", path: `${base}/changes`, overrides: GOVERNED},
    {name: "overview-governed", path: base, overrides: GOVERNED},
    {
        name: "draft-submit",
        path: `${base}/drafts/${uuid("draft")}`,
        overrides: {...GOVERNED, [`drafts/${uuid("draft")}`]: data.draft, proposals: EMPTY},
        act: page => page.getByRole("button", {name: "Submit for approval"}).click(),
    },
    {
        name: "draft-publish-refused",
        path: `${base}/drafts/${uuid("draft")}`,
        overrides: {[`POST drafts/${uuid("draft")}/publish`]: NEEDS_APPROVAL},
        act: async page => {
            await page.getByRole("button", {name: "Publish"}).click();
            await page.getByLabel("What changed and why").fill("Raise player limits");
            await page.getByRole("dialog").getByRole("button", {name: "Publish"}).click();
            await expect(page.getByRole("dialog", {name: "This needs approval"})).toBeVisible();
            await expect(page.getByLabel("Reason")).toHaveValue("Raise player limits");
        },
    },
    {name: "draft-submitted", path: `${base}/drafts/${uuid("draft")}`, overrides: GOVERNED},
    {name: "proposal", path: REVIEW, overrides: review({})},
    {
        name: "proposal-history",
        path: REVIEW,
        overrides: review({}),
        act: page => page.getByRole("heading", {name: "History"}).scrollIntoViewIfNeeded(),
    },
    {
        name: "proposal-approve",
        path: REVIEW,
        overrides: review({}),
        act: async page => {
            await page.getByRole("button", {name: "Approve"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "proposal-invalidated",
        path: REVIEW,
        overrides: review({readiness: data.lapsedReadiness}, data.outdatedDecisions),
    },
    {
        name: "proposal-own",
        path: REVIEW,
        overrides: {
            ...review({submitter: data.draft.author}, [
                {...data.submission, personId: uuid("mira"), actor: data.draft.author},
            ]),
            [`drafts/${uuid("draft")}`]: {...data.submittedDraft, author: data.draft.author},
        },
    },
    {
        name: "proposal-no-permission",
        path: REVIEW,
        overrides: {...review({}), me: principal(["config.read", "release.read", "instance.read"])},
    },
    {name: "proposal-ready", path: REVIEW, overrides: review({readiness: data.readyReadiness})},
    {
        name: "proposal-blocked",
        path: REVIEW,
        overrides: review({
            readiness: {
                ready: false,
                authors: data.readiness.authors,
                requirements: data.readiness.requirements,
                blockers: [{code: "conflict", message: "config/server.yaml was changed in revision 49."}],
            },
        }),
    },
    {
        name: "proposal-published",
        path: REVIEW,
        overrides: review({state: "published", revision: 48, closedAt: "2026-11-30T04:15:00Z"}),
    },
    {
        name: "proposal-administrative",
        path: `${base}/proposals/${uuid("proposal/grant")}`,
        overrides: {
            ...GOVERNED,
            [`proposals/${uuid("proposal/grant")}/decisions`]: {
                items: [{...data.submission, at: data.moveProposal.createdAt}],
            },
        },
    },
    {
        name: "proposal-quota",
        path: `${base}/proposals/${uuid("proposal/quota")}`,
        overrides: {
            ...GOVERNED,
            [`proposals/${uuid("proposal/quota")}`]: data.quotaProposal,
            [`proposals/${uuid("proposal/quota")}/decisions`]: {items: [data.submission]},
        },
    },
    {
        name: "proposal-override",
        path: REVIEW,
        overrides: review({}),
        act: page => openAction(page, "Change request actions", "Emergency override"),
    },
    {name: "deployment-awaiting", path: `${base}/${HELD}`, overrides: hold(0)},
    {name: "deployment-approved", path: `${base}/${HELD}`, overrides: hold(1)},
    {
        name: "deploy-governed",
        path: `${base}/scopes/${north}/state?env=production`,
        overrides: GOVERNED,
        act: async page => {
            await page.getByRole("button", {name: "Deploy to Production"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {name: "policies-empty", path: `${base}/settings/policies`},
    {
        name: "policy-protected",
        path: `${base}/settings/policies`,
        act: async page => {
            await page.getByRole("button", {name: "Add policy"}).first().click();
            await page.getByRole("menuitem", {name: "Protected path"}).click();
            await expect(page.getByLabel("Policy type")).toHaveValue("protected");
            await page.getByLabel("File or folder path").fill("config/private");
        },
    },
    {name: "policies", path: `${base}/settings/policies`, overrides: GOVERNED},
    {
        name: "policy-new",
        path: `${base}/settings/policies`,
        act: async page => {
            await page.getByRole("button", {name: "Add policy"}).first().click();
            await page.getByRole("menuitem", {name: "Approval"}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "policy-history",
        path: `${base}/settings/policies`,
        overrides: GOVERNED,
        act: async page => {
            await page.getByRole("button", {name: "Actions for the publishing policy"}).first().click();
            await page.getByRole("menuitem", {name: /history/i}).click();
            await expect(page.getByRole("dialog").getByText("v2")).toBeVisible();
        },
    },
    {
        name: "scope-policies",
        path: `${base}/scopes/${uuid("survival")}/policies?env=production`,
        overrides: GOVERNED,
    },
    {
        name: "grant-refused",
        path: `${base}/settings/members`,
        overrides: {...GOVERNED, "POST grants": NEEDS_APPROVAL},
        act: async page => {
            await page.getByRole("button", {name: /^Actions for /}).first().click();
            await page.getByRole("menuitem", {name: "Give access"}).click();
            await page.getByRole("dialog").getByRole("button", {name: "Give access"}).click();
            await expect(page.getByRole("dialog", {name: "This needs approval"})).toBeVisible();
        },
    },
    {name: "settings-retention", path: `${base}/settings/retention`},
    {
        name: "content-retention",
        path: `${base}/settings/retention`,
        act: async page => {
            await page.getByRole("button", {name: "Change asset retention"}).click();
            await page.getByLabel("Newest revisions to keep").fill("20");
            await expect(page.getByText("5 asset versions would lose their content")).toBeVisible();
        },
    },
    {
        name: "content-retention-refused",
        path: `${base}/settings/retention`,
        overrides: {...GOVERNED, "PUT retention": NEEDS_APPROVAL},
        act: async page => {
            await page.getByRole("button", {name: "Change asset retention"}).click();
            await page.getByLabel("Days to keep an unused asset").fill("3");
            await page.getByRole("dialog").getByRole("button", {name: "Change asset retention"}).click();
            await expect(page.getByRole("dialog", {name: "This needs approval"})).toBeVisible();
        },
    },
    {
        name: "activity-filters",
        path: `${base}/activity`,
        act: async page => {
            await page.getByRole("button", {name: "Filters"}).click();
            await page.getByLabel("Kind of actor").selectOption("token");
            await expect(page.getByRole("button", {name: "Filters (1)"})).toBeVisible();
            await page.getByLabel("From", {exact: true}).click();
            await expect(page.getByRole("button", {name: "Previous month"})).toBeVisible();
        },
    },
    {
        name: "activity-record",
        path: `${base}/activity`,
        act: async page => {
            await page.getByRole("button", {name: /^Published/}).click();
            await expect(page.getByRole("dialog")).toBeVisible();
        },
    },
    {
        name: "activity-export-cut-short",
        path: `${base}/activity`,
        overrides: {"POST audit/export": "{\"type\":\"header\",\"complete\":true,\"through\":4}\n"},
        act: async page => {
            await page.getByRole("button", {name: "Export"}).click();
            await page.getByRole("dialog").getByRole("button", {name: "Export"}).click();
            await expect(page.getByRole("alert")).toContainText("cut short");
        },
    },
    {
        name: "integrity",
        path: `${base}/activity/integrity`,
        act: async page => {
            await page.getByRole("button", {name: "Verify now"}).click();
            await expect(page.getByText("Intact")).toBeVisible();
        },
    },
    {
        name: "integrity-altered",
        path: `${base}/activity/integrity`,
        overrides: {
            "audit/verification": {
                valid: false,
                checked: 9_117,
                pending: 0,
                problem: {code: "record_altered", sequence: 9_117, message: "The record does not match its hash."},
            },
            "audit/retention": {
                days: 730,
                changedAt: "2026-10-02T01:00:00Z",
                pruned: {...data.checkpoint, sequence: 412},
            },
        },
        act: async page => {
            await page.getByRole("button", {name: "Verify now"}).click();
            await expect(page.getByText("Altered", {exact: true})).toBeVisible();
            await page.getByRole("button", {name: "Compare with a saved checkpoint"}).click();
        },
    },
    {
        name: "retention",
        path: `${base}/activity/integrity`,
        act: async page => {
            await page.getByRole("button", {name: "Change retention"}).click();
            await page.getByText("Remove old records").click();
            await expect(page.getByText("cannot be restored")).toBeVisible();
        },
    },
    {name: "installation", path: `${base}/activity/installation`},
    {
        name: "installation-unhealthy",
        path: `${base}/activity/installation`,
        overrides: {"audit/health": {...data.health, healthy: false, brokenChains: 1, verificationFailures: 2}},
    },
    {name: "providers", path: `${base}/settings/providers`},
    {name: "providers-empty", path: `${base}/settings/providers`, overrides: {"identity-providers": EMPTY}},
    {
        name: "providers-stale",
        path: `${base}/settings/providers`,
        overrides: {"me/security": {...data.security, fresh: false}},
    },
    {
        name: "provider-edit",
        path: `${base}/settings/providers`,
        act: async page => {
            await page.getByRole("button", {name: "Actions for Tidewater Directory"}).click();
            await page.getByRole("menuitem", {name: "Edit"}).click();
            await expect(page.getByLabel("New client secret (optional)")).toHaveValue("");
        },
    },
    {
        name: "provider-delete-refused",
        path: `${base}/settings/providers`,
        overrides: {
            [`DELETE identity-providers/${uuid("directory")}`]: refuse(409, "provider_in_use", "A workspace uses it."),
        },
        act: async page => {
            await page.getByRole("button", {name: "Actions for Tidewater Directory"}).click();
            await page.getByRole("menuitem", {name: "Delete"}).click();
            await page.getByRole("button", {name: "Delete provider"}).click();
            await expect(page.getByRole("alert")).toContainText("A workspace uses it.");
        },
    },
    {name: "users", path: `${base}/settings/users`},
    {
        name: "user-reset",
        path: `${base}/settings/users`,
        overrides: {
            [`POST users/${uuid("jonas")}/reset`]: new Status(201, {
                code: "vtx_EXAMPLE_ONLY_7Q2M9KD4",
                expiresAt: "2026-11-30T05:20:00Z",
            }),
        },
        act: async page => {
            await page.getByRole("button", {name: "Actions for Jonas Lindqvist"}).click();
            await page.getByRole("menuitem", {name: "Issue a reset code"}).click();
            await expect(page.getByRole("dialog").getByText("survive a reset")).toBeVisible();
            await page.getByRole("button", {name: "Issue reset code"}).click();
            await expect(page.getByText("vtx_EXAMPLE_ONLY_7Q2M9KD4")).toBeVisible();
        },
    },
    {name: "encryption-keys", path: `${base}/settings/keys`},
    {
        name: "encryption-keys-failed",
        path: `${base}/settings/keys`,
        overrides: {"master-keys": refuse(403, "forbidden", "Not allowed.")},
    },
    {
        name: "members-mappings-empty",
        path: `${base}/settings/members`,
        overrides: {"group-mappings": EMPTY},
        act: page => page.getByRole("button", {name: "Map a group"}).scrollIntoViewIfNeeded(),
    },
    {
        name: "mapping-refused",
        path: `${base}/settings/members`,
        overrides: {...GOVERNED, "POST group-mappings": NEEDS_APPROVAL},
        act: async page => {
            await page.getByRole("button", {name: "Map a group"}).click();
            await page.getByLabel("Group", {exact: true}).fill("release-managers");
            await page.getByRole("button", {name: "Map group", exact: true}).click();
            await expect(page.getByRole("dialog", {name: "This needs approval"})).toBeVisible();
        },
    },
    {name: "delivery", path: `${base}/activity/delivery`},
    {
        name: "delivery-empty",
        path: `${base}/activity/delivery`,
        overrides: {"audit/destinations": EMPTY},
    },
    {
        name: "delivery-forbidden",
        path: `${base}/activity/delivery`,
        overrides: {"audit/destinations": refuse(403, "forbidden", "Not allowed.")},
    },
    {
        name: "destination-bucket",
        path: `${base}/activity/delivery`,
        act: async page => {
            await page.getByRole("button", {name: "Add destination"}).click();
            await page.getByRole("dialog").getByText("S3 bucket", {exact: true}).click();
            await expect(page.getByLabel("Access key ID")).toBeVisible();
        },
    },
    {
        name: "destination-governed",
        path: `${base}/activity/delivery`,
        overrides: {...GOVERNED, "POST audit/destinations": NEEDS_APPROVAL},
        act: async page => {
            await page.getByRole("button", {name: "Add destination"}).click();
            await page.getByLabel("Name").fill("Second archive");
            await page.getByLabel("Endpoint").fill("https://archive.tidewater.example/audit");
            await page.getByRole("dialog").getByRole("button", {name: "Add destination"}).click();
            await expect(page.getByRole("button", {name: "Add switched off"})).toBeVisible();
        },
    },
    ...LOOP_SCREENS,
    {name: "datastores", path: `${base}/datastores`},
    {name: "datastores-empty", path: `${base}/datastores`, overrides: {datastores: EMPTY}},
    {
        name: "datastore-create",
        path: `${base}/datastores`,
        act: async page => {
            await page.getByRole("button", {name: "Add database"}).click();
            await expect(page.getByRole("dialog", {name: "Add a database"})).toBeVisible();
        },
    },
    {
        name: "datastore-detail",
        path: `${base}/datastores`,
        act: async page => {
            await page.getByRole("button", {name: "main-db", exact: true}).click();
            await expect(detailsOf(page).getByRole("heading", {name: "main-db"})).toBeVisible();
            await expect(page.getByText("database.password").first()).toBeVisible();
        },
    },
    {
        name: "datastore-reveal",
        path: `${base}/datastores`,
        act: async page => {
            await page.getByRole("button", {name: "main-db", exact: true}).click();
            await page.getByRole("button", {name: "Actions for password"}).click();
            await page.getByRole("menuitem", {name: "Reveal value"}).click();
            await expect(page.getByText(data.revealedDatastoreOutput.value)).toBeVisible();
        },
    },
    {
        name: "datastore-output-dialog",
        path: `${base}/datastores`,
        act: async page => {
            await page.getByRole("button", {name: "main-db", exact: true}).click();
            await page.getByRole("button", {name: "Add output"}).click();
            await expect(page.getByRole("dialog", {name: "Add output"})).toBeVisible();
        },
    },
    {
        name: "datastore-rotate-dialog",
        path: `${base}/datastores`,
        act: async page => {
            await page.getByRole("button", {name: "main-db", exact: true}).click();
            await page.getByRole("button", {name: "Actions for password"}).click();
            await page.getByRole("menuitem", {name: "Rotate", exact: true}).click();
            await expect(page.getByRole("dialog", {name: "Rotate password"})).toBeVisible();
        },
    },
    {
        name: "datastore-bind-dialog",
        path: `${base}/datastores`,
        act: async page => {
            await page.getByRole("button", {name: "main-db", exact: true}).click();
            await page.getByRole("button", {name: "Give access"}).click();
            await expect(page.getByRole("dialog", {name: "Give an application access"})).toBeVisible();
        },
    },
    {
        name: "datastore-operate-dialog",
        path: `${base}/datastores`,
        act: async page => {
            await page.getByRole("button", {name: "main-db", exact: true}).click();
            await page.getByRole("button", {name: "Run operation"}).click();
            await expect(page.getByRole("dialog", {name: "Run a driver operation"})).toBeVisible();
        },
    },
    {name: "access", path: `${base}/access`},
    {name: "access-self", path: `${base}/access/self`},
    {
        name: "access-bulk-preview",
        path: `${base}/access`,
        overrides: {"POST access/bulk/preview": accessBulkPreview},
        act: async page => {
            await page.getByRole("button", {name: "Change access"}).click();

            const dialog = page.getByRole("dialog", {name: "Change access for several people"});

            await expect(dialog).toBeVisible();
            await dialog.getByRole("checkbox", {name: /Aroha Ngata/}).check();
            await dialog.getByRole("checkbox", {name: "/games group", exact: true}).check();
            await dialog.getByRole("button", {name: "Preview", exact: true}).click();
            await expect(dialog.getByText("Ready to apply")).toBeVisible();
            await expect(dialog.getByText(/Gains/).first()).toBeVisible();
        },
    },
    {
        name: "access-bulk-waiting",
        path: `${base}/access`,
        overrides: {
            "POST access/bulk/preview": {...accessBulkPreview, approvalsRequired: true},
        },
        act: async page => {
            await page.getByRole("button", {name: "Change access"}).click();

            const dialog = page.getByRole("dialog", {name: "Change access for several people"});

            await dialog.getByRole("checkbox", {name: /Aroha Ngata/}).check();
            await dialog.getByRole("checkbox", {name: "/games group", exact: true}).check();
            await dialog.getByRole("button", {name: "Preview", exact: true}).click();
            await expect(dialog.getByText("A policy requires approval; apply cannot continue")).toBeVisible();
            await expect(dialog.getByRole("button", {name: "Apply changes"})).toBeDisabled();
        },
    },
];

async function open(page: Page, screen: Screen, size: keyof typeof SIZES): Promise<void> {
    await serve(page, screen.overrides);

    if (screen.working === true) {
        await page.addInitScript(
            ([key, value]) => localStorage.setItem(key, value),
            [`runtime.draft.${uuid("workspace")}`, uuid("draft")] as const,
        );
    }

    if (screen.explorer === true) {
        await page.addInitScript(() => localStorage.setItem("runtime.files.mode", "explorer"));
    }

    await page.goto(screen.path);

    const placeholders = page.locator("[role=status][aria-label]");

    if (screen.loading === true) {
        await expect(placeholders.first()).toBeVisible();
    } else {
        await expect(page.getByRole("heading", {level: 1}).or(page.getByRole("alert"))
            .or(page.getByText("You have no access")).first()).toBeVisible();

        await expect(placeholders).toHaveCount(0);
    }

    await screen.act?.(page, size);
    await settle(page);
}

/** Waits for fonts, lazy code panes and finite animations to finish before a screen is measured or captured. */
async function settle(page: Page): Promise<void> {
    // CodeMirror loads lazily, so its plain fallback must give way to a focusable editor before axe looks.
    await page.waitForFunction(() => {
        const panes = document.querySelectorAll("[data-code-pane]").length;

        return document.querySelectorAll("[data-code-pane] pre").length === 0
            && document.querySelectorAll(".cm-editor").length === panes;
    });

    await page.evaluate(async () => {
        await document.fonts.ready;
        await new Promise<void>(resolve => requestAnimationFrame(() => resolve()));

        const finite = (): Animation[] => document.getAnimations().filter(animation => {
            const timing = animation.effect?.getComputedTiming();

            return timing?.iterations !== Infinity && animation.playState === "running";
        });

        await Promise.all(finite().map(animation => animation.finished.catch(() => undefined)));
        await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
        await Promise.all(finite().map(animation => animation.finished.catch(() => undefined)));
    });
}

for (const [size, viewport] of Object.entries(SIZES) as [keyof typeof SIZES, typeof SIZES.desktop][]) {
    for (const theme of ["light", "dark"] as const) {
        test.describe(`${size} ${theme}`, () => {
            test.use({viewport, colorScheme: theme, hasTouch: size === "phone"});

            for (const screen of SCREENS) {
                test(screen.name, async ({page}) => {
                    const problems: string[] = [];

                    page.on("pageerror", error => problems.push(error.message));

                    await open(page, screen, size);

                    // Infinite animations, such as spinners, have no final frame, so freeze them for the capture.
                    await page.screenshot({
                        animations: "disabled",
                        path: `${OUTPUT}/${size}-${theme}/${screen.name}.png`,
                    });

                    const overflow = await page.evaluate(() =>
                        document.documentElement.scrollWidth - document.documentElement.clientWidth);

                    const {violations} = await new AxeBuilder({page})
                        .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
                        .analyze();

                    expect.soft(overflow, "horizontal overflow").toBeLessThanOrEqual(0);

                    const faults: readonly string[] = violations.flatMap(({id, nodes}) => nodes.slice(0, 4)
                        .map(node => `${id}: ${String(node.target[0])} ${node.any[0]?.message ?? ""}`));

                    expect.soft(faults).toEqual([]);

                    expect(problems).toEqual([]);
                });
            }
        });
    }
}

// A window of 320 by 256 pixels is what 400% zoom leaves of 1280 by 1024.
test.describe("reflow at 400% zoom", () => {
    test.use({viewport: {width: 320, height: 256}});

    for (const screen of SCREENS) {
        test(screen.name, async ({page}) => {
            await open(page, screen, "phone");

            const overflow = await page.evaluate(() =>
                document.documentElement.scrollWidth - document.documentElement.clientWidth);

            const reading = await page.evaluate(() => document.querySelector("main")?.clientHeight);

            expect(overflow, "horizontal overflow").toBeLessThanOrEqual(0);

            // Pages outside the shell have no `main` element of their own to squeeze.
            expect(reading ?? 256, "height left for the page").toBeGreaterThanOrEqual(96);
        });
    }
});
