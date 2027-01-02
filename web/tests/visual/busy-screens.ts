import type {Page} from "@playwright/test";

import type {Schema} from "../../src/api/client";

import * as data from "./fixtures";
import {ago, uuid} from "./fixtures";
import {FLEET, fleetInstances, fleetScopes} from "./fleet-fixtures";
import * as loop from "./loop-fixtures";
import type {Screen} from "./screen";
import type {Overrides} from "./serve";

const base = "/tidewater";

const [mira, jonas] = [data.draft.author, data.drafts[1]!.author];
const people: readonly Schema<"Actor">[] = [mira, jonas, mira, mira, jonas];

const applications = fleetScopes.filter(({kind}) => kind === "application");
const releases = (FLEET["releases"] as (address: URL) => {items: Schema<"Release">[]})(new URL("http://localhost/")).items;
const current = releases.filter(({revision}) => revision !== 31);

const portal = uuid("fleet/customer-support-portal");

const TITLES: readonly string[] = [
    "Raise player limits for the weekend",
    "Point the support portal at the new mail relay",
    "Longer autosave on Skyward Isles",
    "Build Battle: two new arenas and a shorter lobby timer",
    "Rotate the gateway address of the moderation bot",
    "Cache resized images for a week",
    "Update the message of the day for the winter event, and remove last year's announcements from every lobby",
    "Allow staff through the network proxy during maintenance",
];

const deployments: readonly Schema<"Deployment">[] = Array.from({length: 34}, (_, index) => {
    const release = current[index % current.length]!;

    const own = fleetInstances.filter(item => item.applicationId === release.applicationId
        && item.environmentId === release.environmentId);

    const model = data.deployments[index < 2 ? 0 : index % 9 === 4 ? 3 : 1]!;
    const failed: number = model.state === "failed" ? 1 : 0;

    return {
        ...model,
        id: uuid(`busy/deployment/${index}`),
        applicationId: release.applicationId,
        environmentId: release.environmentId,
        releaseId: release.id,
        author: people[index % people.length]!,
        progress: {total: own.length, succeeded: index < 2 ? 1 : own.length - failed, failed},
        steps: [],
        createdAt: ago(4 + index * index * 23),
    };
});

const revisions: readonly Schema<"Revision">[] = Array.from({length: 40}, (_, index) => ({
    ...data.revisions[index % data.revisions.length]!,
    id: uuid(`busy/revision/${index}`),
    number: 148 - index,
    message: TITLES[index % TITLES.length]!,
    changeCount: 1 + index * 7 % 12,
    author: people[index % people.length]!,
    createdAt: ago(8 + index * 60 * 9),
}));

const drafts: readonly Schema<"Draft">[] = TITLES.map((title, index) => ({
    ...data.draft,
    id: index === 0 ? data.draft.id : uuid(`busy/draft/${index}`),
    title,
    baseRevision: 148 - index * 3,
    changeCount: 1 + index * 5 % 9,
    author: people[index % people.length]!,
    updatedAt: ago(3 + index * index * 90),
}));

const ACTIONS: readonly (readonly [string, Record<string, unknown>])[] = [
    ["deployment.created", {}],
    ["revision.published", {number: 148, message: TITLES[0]}],
    ["instance.commanded", {name: "restart"}],
    ["secret.revealed", {name: "support-portal-database", version: 3}],
    ["console.command_sent", {}],
    ["file.written", {path: "plugins/claims.json"}],
    ["grant.created", {role: "operator"}],
    ["workflow.started", {name: "Nightly restart and backup"}],
];

const audits: readonly Schema<"Audit">[] = Array.from({length: 48}, (_, index) => {
    const [action, details] = ACTIONS[index * 5 % ACTIONS.length]!;
    const instance = fleetInstances[index * 11 % fleetInstances.length]!;

    return {
        ...data.audits[0]!,
        id: uuid(`busy/audit/${index}`),
        at: ago(2 + index * 17),
        actor: people[index % people.length]!,
        action,
        resourceKind: action.split(".")[0]!,
        outcome: index % 13 === 6 ? "denied" : "succeeded",
        ...(index % 13 === 6 ? {code: "forbidden"} : {}),
        occurrences: index % 11 === 3 ? 4 : 1,
        scopeId: instance.applicationId,
        environmentId: instance.environmentId,
        details,
    };
});

const liveChanges = Array.from({length: 32}, (_, index) => {
    const model = loop.liveChanges[index % loop.liveChanges.length]!;
    const instance = fleetInstances[index * 7 % fleetInstances.length]!;

    return {
        ...model,
        id: uuid(`busy/change/${index}`),
        applicationId: instance.applicationId,
        environmentId: instance.environmentId,
        instanceId: instance.id,
        instanceName: instance.name,
        instances: [],
        latestAt: ago(3 + index * 21),
    };
});

const loopTargets: readonly Schema<"LoopTarget">[] = applications.map(({id}, index) => {
    const {suspension, ...target} = loop.loopTargets[index % loop.loopTargets.length]!;

    return {...target, ...(index === 0 && suspension !== undefined ? {suspension} : {}), applicationId: id};
});

/** What one application ran over the last weeks. */
const history: readonly Schema<"Release">[] = Array.from({length: 18}, (_, index) => {
    const latest = current.find(({applicationId}) => applicationId === portal)!;

    return {
        ...latest,
        ...(index === 0 ? {} : {id: uuid(`busy/release/${index}`)}),
        digest: (0xe9ff85b0 - index * 0x1234567).toString(16).repeat(8),
        revision: 148 - index * 3,
        fileCount: 21 - Math.floor(index / 4),
        author: people[index % people.length]!,
        createdAt: ago(40 + index * 60 * 31),
    };
});

/** The workspace with about sixty instances, as it looks after months of drafts, deployments, and live edits. */
const BUSY: Overrides = {
    ...loop.LOOPED,
    ...FLEET,
    deployments: {items: deployments},
    revisions: {items: revisions},
    drafts: {items: drafts},
    audit: {items: audits},
    "loop/changes": (address: URL) => {
        const states = address.searchParams.getAll("state");

        return {items: liveChanges.filter(({state}) => states.length === 0 || states.includes(state))};
    },
    "loop/targets": (address: URL) => ({
        items: loopTargets.filter(({suspension}) => address.searchParams.get("suspended") !== "true"
            || suspension !== undefined),
    }),
    releases: {items: history},
    ...Object.fromEntries(history.map(item => [`releases/${item.id}`, item])),
    "discovery/files": {
        items: Array.from({length: 24}, (_, index) => {
            const instance = fleetInstances[index * 5 % fleetInstances.length]!;

            return {
                ...loop.foundFiles[index % loop.foundFiles.length]!,
                id: uuid(`busy/file/${index}`),
                applicationId: instance.applicationId,
                environmentId: instance.environmentId,
                instanceId: instance.id,
                instanceName: instance.name,
            };
        }),
    },
};

/** The lists of changes, deployments, and activity at the size that they are designed for. */
export const BUSY_SCREENS: readonly Screen[] = [
    {name: "busy-drafts", path: `${base}/changes`, overrides: BUSY},
    {name: "busy-revisions", path: `${base}/changes?show=published`, overrides: BUSY},
    {name: "busy-live-changes", path: `${base}/loop`, overrides: BUSY},
    {name: "busy-live-applications", path: `${base}/loop/applications`, overrides: BUSY},
    {name: "busy-live-files", path: `${base}/loop/files`, overrides: BUSY},
    {name: "busy-deployments", path: `${base}/deployments`, overrides: BUSY},
    {name: "busy-releases", path: `${base}/scopes/${portal}/releases?env=production`, overrides: BUSY},
    {name: "busy-activity", path: `${base}/activity`, overrides: BUSY},
    {
        name: "busy-activity-filtered",
        path: `${base}/activity?state=denied&actor=user&from=2026-11-01`,
        overrides: BUSY,
        act: async (page: Page): Promise<void> => {
            await page.getByLabel("Kind of actor").waitFor();
            await page.getByRole("button", {name: "Filters (2)"}).waitFor();
        },
    },
    {
        name: "loop-settings-table",
        path: `${base}/scopes/${uuid("northreach")}/policies?env=production`,
        overrides: loop.LOOPED,
        act: async (page: Page): Promise<void> => {
            await page.getByText("Every setting and the policy behind it").click();
            await page.getByRole("table", {name: "Live change settings in effect"}).waitFor();
        },
    },
];
