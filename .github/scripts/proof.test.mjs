import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import { RELEASE_JOBS, WORKFLOW_PATH, findProof, judgeJobs, mayPublish } from "./proof.mjs";

const REPOSITORY = "vontask/runtime";
const SHA = "1111111111111111111111111111111111111111";

function run(overrides = {}) {
    return {
        id: 7,
        path: WORKFLOW_PATH,
        event: "push",
        head_branch: "main",
        head_sha: SHA,
        status: "completed",
        conclusion: "success",
        repository: { full_name: REPOSITORY },
        head_repository: { full_name: REPOSITORY },
        ...overrides,
    };
}

function jobs(conclusions = {}) {
    return [...RELEASE_JOBS, "integration (1/3)"].map(name => ({
        name,
        status: "completed",
        conclusion: conclusions[name] ?? "success",
    }));
}

function decide(runs, loaded = jobs()) {
    return findProof({ repository: REPOSITORY, sha: SHA }, {
        listRuns: () => runs,
        loadJobs: () => loaded,
    });
}

test("accepts a run on main in which every job succeeded", () => {
    assert.deepEqual(decide([run()]), { verified: true, reason: "run 7: every job ran and succeeded" });
});

test("refuses a successful run that skipped the code jobs", () => {
    const skipped = Object.fromEntries(
        RELEASE_JOBS.filter(name => !["changes", "docs"].includes(name)).map(name => [name, "skipped"]),
    );
    const result = decide([run()], jobs(skipped));

    assert.equal(result.verified, false);
    assert.match(result.reason, /did not run and succeed: lint,/);
});

test("refuses a run in which any one job is missing, skipped, or failed", () => {
    for (const name of RELEASE_JOBS) {
        assert.equal(judgeJobs(jobs().filter(job => job.name !== name)).verified, false, `${name} missing`);

        for (const conclusion of ["skipped", "failure", "cancelled", "neutral", "timed_out"]) {
            assert.equal(judgeJobs(jobs({ [name]: conclusion })).verified, false, `${name} ${conclusion}`);
        }
    }
});

test("refuses a run with a skipped job that the list of required jobs does not know", () => {
    assert.equal(judgeJobs([...jobs(), { name: "new", status: "completed", conclusion: "skipped" }]).verified, false);
});

test("refuses a run without jobs", () => {
    assert.equal(decide([run()], []).verified, false);
});

test("refuses a run that failed, was cancelled, or has not finished", () => {
    for (const conclusion of ["failure", "cancelled", "timed_out", "neutral", "skipped", "action_required"]) {
        assert.equal(decide([run({ conclusion })]).verified, false, conclusion);
    }

    for (const status of ["queued", "in_progress", "waiting", "pending", "requested"]) {
        assert.equal(decide([run({ status, conclusion: null })]).verified, false, status);
    }
});

test("refuses a commit without a run", () => {
    assert.equal(decide([]).verified, false);
});

test("refuses runs that are not pushes to main of this repository's own workflow", () => {
    const untrusted = {
        "pull request": { event: "pull_request" },
        "manual run": { event: "workflow_dispatch" },
        "another branch": { head_branch: "v1.0.0" },
        "another commit": { head_sha: "2".repeat(40) },
        "another workflow": { path: ".github/workflows/release.yml" },
        "a fork": { head_repository: { full_name: "someone/runtime" } },
        "a deleted fork": { head_repository: null },
        "another repository": { repository: { full_name: "someone/runtime" } },
    };

    for (const [name, overrides] of Object.entries(untrusted)) {
        assert.equal(decide([run(overrides)]).verified, false, name);
    }
});

test("judges only the latest run of a commit", () => {
    assert.equal(decide([run({ id: 1 }), run({ id: 2, conclusion: "failure" })]).verified, false);
    assert.equal(decide([run({ id: 2, status: "in_progress", conclusion: null }), run({ id: 1 })]).verified, false);
    assert.equal(decide([run({ id: 1, conclusion: "cancelled" }), run({ id: 2 })]).verified, true);
});

test("refuses when the API fails or answers with something else", () => {
    const input = { repository: REPOSITORY, sha: SHA };
    const fail = () => {
        throw new Error("HTTP 502");
    };

    assert.equal(findProof(input, { listRuns: fail, loadJobs: () => jobs() }).verified, false);
    assert.equal(findProof(input, { listRuns: () => [run()], loadJobs: fail }).verified, false);
    assert.equal(findProof(input, { listRuns: () => undefined, loadJobs: () => jobs() }).verified, false);
    assert.equal(findProof(input, { listRuns: () => [run()], loadJobs: () => undefined }).verified, false);
    assert.equal(findProof({ ...input, sha: "" }, { listRuns: () => [run()], loadJobs: () => jobs() }).verified, false);
});

test("publishes only after a full verification or with proof found", () => {
    for (const verification of ["success", "failure", "cancelled", "skipped", "", undefined]) {
        for (const search of ["success", "failure", "cancelled", "skipped", "", undefined]) {
            for (const verified of ["true", "false", "", undefined]) {
                const expected = verification === "success" ||
                    (verification === "skipped" && search === "success" && verified === "true");

                assert.equal(
                    mayPublish({ verification, search, verified }),
                    expected,
                    `${verification} ${search} ${verified}`,
                );
            }
        }
    }
});

test("requires every job that the workflow defines, by the name it reports", () => {
    const workflow = readFileSync(new URL("../workflows/ci.yml", import.meta.url), "utf8").replaceAll("\r\n", "\n");
    const definitions = workflow.slice(workflow.indexOf("\njobs:")).matchAll(/^ {2}([\w-]+):\n(?: {4}name: (.+)\n)?/gm);
    const defined = [...definitions].map(([, key, name]) => name ?? key);

    // The job `integration` succeeds only when all of its parts did, and a part's name tells how many there are.
    const reported = defined
        .filter(name => !name.startsWith("integration ("))
        .flatMap(name => name === "containers"
            ? ["server", "agent", "updater"].map(component => `containers (${component})`)
            : [name]);

    assert.deepEqual(reported.toSorted(), RELEASE_JOBS.toSorted());
});
