import assert from "node:assert/strict";
import test from "node:test";

import {
    CODE_JOBS,
    DOCS_JOBS,
    MARKER_STEP,
    WINDOWS_JOBS,
    classifyPaths,
    pathCategories,
    planChanges,
    requiredJobs,
    runVerifiedCategories,
    selectBases,
} from "./classify.mjs";

const HEAD = "ffffffffffffffffffffffffffffffffffffffff";
const VERIFIED = "1111111111111111111111111111111111111111";
const NEXT = "2222222222222222222222222222222222222222";
const DOCS_RUN = "3333333333333333333333333333333333333333";
const REPOSITORY = "vontask/runtime";

function changesJob(current = true) {
    return {
        name: "changes",
        conclusion: "success",
        steps: [{ name: current ? MARKER_STEP : "Classify changed paths" }],
    };
}

function allSuccessJobs(current = false) {
    return [
        changesJob(current),
        ...CODE_JOBS.map(name => ({ name, conclusion: "success" })),
        ...WINDOWS_JOBS.map(name => ({ name, conclusion: "success" })),
        ...DOCS_JOBS.map(name => ({ name, conclusion: "success" })),
    ];
}

function oldDocsOnlyJobs() {
    return [
        changesJob(false),
        ...DOCS_JOBS.map(name => ({ name, conclusion: "success" })),
        ...CODE_JOBS.map(name => ({ name, conclusion: "skipped" })),
        { name: "containers", conclusion: "skipped" },
        ...WINDOWS_JOBS.map(name => ({ name, conclusion: "skipped" })),
    ];
}

function newDocsOnlyJobs() {
    return [
        changesJob(true),
        ...DOCS_JOBS.map(name => ({ name, conclusion: "success" })),
        ...CODE_JOBS.map(name => ({ name, conclusion: "skipped" })),
        { name: "containers", conclusion: "skipped" },
        ...WINDOWS_JOBS.map(name => ({ name, conclusion: "skipped" })),
    ];
}

function pushPlan({ runs = [], jobsByRun = {}, ancestors = {}, diffs = {}, overrides = {} }) {
    const warnings = [];
    const deps = {
        fetchHistory() {},
        diffPaths(base) {
            if (!(base in diffs)) {
                throw new Error(`missing diff for ${base}`);
            }

            return diffs[base];
        },
        isAncestor(candidate) {
            return ancestors[candidate] ?? false;
        },
        listSuccessfulMainRuns() {
            return runs;
        },
        loadJobs(_repository, runId) {
            if (!(runId in jobsByRun)) {
                throw new Error(`missing jobs for ${runId}`);
            }

            return jobsByRun[runId];
        },
        warn(message) {
            warnings.push(message);
        },
        ...overrides,
    };
    const result = planChanges({
        eventName: "push",
        full: false,
        ref: "refs/heads/main",
        sha: HEAD,
        baseSha: "0000000000000000000000000000000000000000",
        repository: REPOSITORY,
    }, deps);

    return { result, warnings };
}

test("classifies documentation paths only as documentation", () => {
    assert.deepEqual(pathCategories(["docs/guide.md", "+docs/notes.txt", "README.md", "web/README.mdx"]), {
        code: false,
        docs: true,
        windows: false,
    });
    assert.deepEqual(pathCategories(["internal/server.go"]), {
        code: true,
        docs: false,
        windows: true,
    });
    assert.deepEqual(pathCategories(["web/src/app.tsx", "sdk/dashboard/src/index.ts"]), {
        code: true,
        docs: false,
        windows: false,
    });
});

test("runs the code jobs for documentation after cancelled code", () => {
    const { result, warnings } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        jobsByRun: { 1: allSuccessJobs(true) },
        ancestors: { [VERIFIED]: true },
        diffs: { [VERIFIED]: ["internal/server.go", "docs/guide.md"] },
    });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
    assert.deepEqual(warnings, []);
});

test("runs the code jobs for documentation after failed code", () => {
    const { result } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        jobsByRun: { 1: allSuccessJobs(false) },
        ancestors: { [VERIFIED]: true },
        diffs: { [VERIFIED]: ["internal/agent/agent.go", "docs/guide.md"] },
    });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
});

test("skips the code jobs for documentation after verified code", () => {
    const { result } = pushPlan({
        runs: [{ id: 2, headSha: NEXT }],
        jobsByRun: { 2: allSuccessJobs(true) },
        ancestors: { [NEXT]: true },
        diffs: { [NEXT]: ["docs/guide.md"] },
    });

    assert.deepEqual(result, { code: false, docs: true, windows: false, verified: false });
});

test("does not trust an old documentation-only run after cancelled code", () => {
    const { result } = pushPlan({
        runs: [
            { id: 2, headSha: DOCS_RUN },
            { id: 1, headSha: VERIFIED },
        ],
        jobsByRun: {
            2: oldDocsOnlyJobs(),
            1: allSuccessJobs(false),
        },
        ancestors: { [DOCS_RUN]: true, [VERIFIED]: true },
        diffs: {
            [DOCS_RUN]: ["docs/second.md"],
            [VERIFIED]: ["internal/server.go", "docs/first.md", "docs/second.md"],
        },
    });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
});

test("skips code after a new-scheme documentation run verified a cancelled code push", () => {
    const { result } = pushPlan({
        runs: [{ id: 2, headSha: DOCS_RUN }],
        jobsByRun: { 2: newDocsOnlyJobs() },
        ancestors: { [DOCS_RUN]: true },
        diffs: { [DOCS_RUN]: ["docs/guide.md"] },
    });

    assert.deepEqual(result, { code: false, docs: true, windows: false, verified: false });
});

test("runs the Windows job for web after cancelled Go", () => {
    const { result } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        jobsByRun: { 1: allSuccessJobs(false) },
        ancestors: { [VERIFIED]: true },
        diffs: { [VERIFIED]: ["internal/agent/agent.go", "web/src/app.tsx"] },
    });

    assert.deepEqual(result, { code: true, docs: false, windows: true, verified: false });
});

test("accepts an old successful run as a verified base", () => {
    const { result } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        jobsByRun: { 1: allSuccessJobs(false) },
        ancestors: { [VERIFIED]: true },
        diffs: { [VERIFIED]: ["docs/guide.md"] },
    });

    assert.deepEqual(result, { code: false, docs: true, windows: false, verified: false });
});

test("runs everything on the first run after the fix without a trustworthy base", () => {
    const { result, warnings } = pushPlan({
        runs: [{ id: 2, headSha: DOCS_RUN }],
        jobsByRun: { 2: oldDocsOnlyJobs() },
        ancestors: { [DOCS_RUN]: true },
        diffs: { [DOCS_RUN]: ["docs/guide.md"] },
    });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
    assert.equal(warnings.length, 1);
});

test("runs everything when no successful main run exists", () => {
    const { result, warnings } = pushPlan({ runs: [] });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
    assert.equal(warnings.length, 1);
});

test("runs everything when listing main runs fails", () => {
    const { result, warnings } = pushPlan({
        overrides: {
            listSuccessfulMainRuns() {
                throw new Error("API unavailable");
            },
        },
    });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
    assert.equal(warnings.length, 1);
});

test("runs everything when reading run jobs fails", () => {
    const { result, warnings } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        ancestors: { [VERIFIED]: true },
    });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
    assert.equal(warnings.length, 1);
});

test("runs everything when the verified base is not an ancestor", () => {
    const { result, warnings } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        jobsByRun: { 1: allSuccessJobs(false) },
        ancestors: { [VERIFIED]: false },
        diffs: { [VERIFIED]: ["docs/guide.md"] },
    });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
    assert.equal(warnings.length, 1);
});

test("runs everything when the base diff fails", () => {
    const { result, warnings } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        jobsByRun: { 1: allSuccessJobs(false) },
        ancestors: { [VERIFIED]: true },
        diffs: {},
    });

    assert.deepEqual(result, { code: true, docs: true, windows: true, verified: false });
    assert.equal(warnings.length, 1);
});

test("preserves pull request path classification", () => {
    const cases = [
        { paths: ["docs/guide.md"], expected: { code: false, docs: true, windows: false } },
        { paths: ["internal/server.go"], expected: { code: true, docs: false, windows: true } },
        { paths: ["web/src/app.tsx"], expected: { code: true, docs: false, windows: false } },
        { paths: ["docs/guide.md", "web/src/app.tsx"], expected: { code: true, docs: true, windows: false } },
    ];

    for (const { paths, expected } of cases) {
        const result = planChanges({
            eventName: "pull_request",
            full: false,
            ref: "refs/pull/1/merge",
            sha: HEAD,
            baseSha: VERIFIED,
            repository: REPOSITORY,
        }, {
            fetchBase() {},
            diffPaths() {
                return paths;
            },
        });

        assert.deepEqual(result, { ...expected, verified: false });
    }
});

test("full and workflow_call runs verify everything without reading history", () => {
    const deps = {
        fetchHistory() {
            throw new Error("must not run");
        },
    };

    assert.deepEqual(planChanges({
        eventName: "workflow_call",
        full: false,
        ref: "refs/tags/v1.0.0",
        sha: HEAD,
        baseSha: "",
        repository: REPOSITORY,
    }, deps), { code: true, docs: true, windows: true, verified: false });
    assert.deepEqual(planChanges({
        eventName: "push",
        full: true,
        ref: "refs/heads/main",
        sha: HEAD,
        baseSha: "",
        repository: REPOSITORY,
    }, deps), { code: true, docs: true, windows: true, verified: false });
});

test("pull request verification requires every code job including all containers", () => {
    const required = requiredJobs({ code: true, docs: false, windows: false });

    assert.ok(required.includes("changes"));
    assert.ok(required.includes("containers (server)"));
    assert.ok(required.includes("containers (agent)"));
    assert.ok(required.includes("containers (updater)"));
    assert.ok(!required.includes("docs"));
    assert.ok(!required.includes("unit (windows-2025)"));
});

test("uses pull request checks only when they completed the required jobs", () => {
    let seen = null;
    const { result } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        jobsByRun: { 1: allSuccessJobs(true) },
        ancestors: { [VERIFIED]: true },
        diffs: { [VERIFIED]: ["docs/guide.md"] },
        overrides: {
            checkPullRequestVerified(input) {
                seen = input;

                return true;
            },
        },
    });

    assert.deepEqual(result, { code: false, docs: true, windows: false, verified: true });
    assert.deepEqual(seen.required, ["changes", "docs"]);
});

test("ignores a failed pull request check lookup and still classifies paths", () => {
    const { result, warnings } = pushPlan({
        runs: [{ id: 1, headSha: VERIFIED }],
        jobsByRun: { 1: allSuccessJobs(true) },
        ancestors: { [VERIFIED]: true },
        diffs: { [VERIFIED]: ["docs/guide.md"] },
        overrides: {
            checkPullRequestVerified() {
                throw new Error("API unavailable");
            },
        },
    });

    assert.deepEqual(result, { code: false, docs: true, windows: false, verified: false });
    assert.equal(warnings.length, 1);
});

test("keeps the push override that runs Windows whenever code runs", () => {
    assert.deepEqual(classifyPaths(["web/src/app.tsx"], "push"), {
        code: true,
        docs: false,
        windows: true,
    });
});

test("current-scheme runs verify every category even when jobs were skipped", () => {
    assert.deepEqual(
        [...runVerifiedCategories(newDocsOnlyJobs())].sort(),
        ["code", "docs", "windows"],
    );
    assert.deepEqual(
        [...runVerifiedCategories(oldDocsOnlyJobs())].sort(),
        ["docs"],
    );
});

test("selectBases stops at the bounded number of runs", () => {
    const calls = [];
    const bases = selectBases(
        [
            { id: 1, headSha: NEXT },
            { id: 2, headSha: VERIFIED },
        ],
        {
            isAncestor: () => true,
            loadJobs(runId) {
                calls.push(runId);

                return oldDocsOnlyJobs();
            },
            maxRuns: 1,
        },
    );

    assert.deepEqual(calls, [1]);
    assert.deepEqual(bases, { code: null, docs: NEXT, windows: null });
});
