// Decides whether a release may rely on the continuous integration run that main already had for the tagged commit.
// Every doubt is answered with no, and the release then runs the full verification itself.

import { execFileSync } from "node:child_process";
import { appendFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { requiredJobs } from "./classify.mjs";

export const WORKFLOW_PATH = ".github/workflows/ci.yml";
export const RELEASE_JOBS = requiredJobs({ code: true, docs: true, windows: true });

const QUERY_TIMEOUT = 60_000;

function refuse(reason) {
    return { verified: false, reason };
}

// The query already filters by these fields. They are checked again so that a filter the API ignores cannot widen
// what is trusted to a pull request, a fork, or another commit.
function isTrusted(run, { repository, sha }) {
    return run.path === WORKFLOW_PATH &&
        run.event === "push" &&
        run.head_branch === "main" &&
        run.head_sha === sha &&
        run.repository?.full_name === repository &&
        run.head_repository?.full_name === repository;
}

// A skipped job leaves a run successful, so the conclusion of the run alone proves nothing. Every job has to have
// succeeded, which covers jobs added later, and every job that a release needs has to be among them.
export function judgeJobs(jobs) {
    const unproven = jobs.filter(job => job.status !== "completed" || job.conclusion !== "success");

    if (unproven.length > 0) {
        return refuse(`these jobs did not run and succeed: ${unproven.map(job => job.name).join(", ")}`);
    }

    const succeeded = new Set(jobs.map(job => job.name));
    const missing = RELEASE_JOBS.filter(name => !succeeded.has(name));

    if (missing.length > 0) {
        return refuse(`the run has no such jobs: ${missing.join(", ")}`);
    }

    return { verified: true, reason: "every job ran and succeeded" };
}

export function findProof(input, { listRuns, loadJobs }) {
    if (!input.repository || !/^[0-9a-f]{40}$/.test(input.sha)) {
        return refuse("the repository or the commit is unknown");
    }

    try {
        const trusted = listRuns(input).filter(run => isTrusted(run, input));

        if (trusted.length === 0) {
            return refuse("main has no continuous integration run for this commit");
        }

        // An earlier success does not outweigh a later run of the same commit that failed or has not finished.
        const latest = trusted.reduce((newest, run) => run.id > newest.id ? run : newest);

        if (latest.status !== "completed" || latest.conclusion !== "success") {
            return refuse(`run ${latest.id} is ${latest.conclusion ?? latest.status}`);
        }

        const { verified, reason } = judgeJobs(loadJobs(input.repository, latest.id));

        return { verified, reason: `run ${latest.id}: ${reason}` };
    } catch (error) {
        return refuse(`the runs could not be read: ${error.message.split("\n", 1)[0]}`);
    }
}

// The full verification counts whenever it ran. It may be missing only if the search itself succeeded and found proof.
export function mayPublish({ verification, search, verified }) {
    if (verification === "success") {
        return true;
    }

    return verification === "skipped" && search === "success" && verified === "true";
}

function readPayload(endpoint, field) {
    const output = execFileSync("gh", ["api", endpoint], {
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
        timeout: QUERY_TIMEOUT,
    });
    const payload = JSON.parse(output);
    const entries = payload[field];

    if (!Array.isArray(entries) || payload.total_count !== entries.length) {
        throw new Error(`the response does not hold all ${field}`);
    }

    return entries;
}

function cliDependencies() {
    return {
        listRuns({ repository, sha }) {
            const query = `branch=main&event=push&head_sha=${sha}&per_page=100`;

            return readPayload(`repos/${repository}/actions/workflows/ci.yml/runs?${query}`, "workflow_runs");
        },
        loadJobs(repository, runId) {
            return readPayload(`repos/${repository}/actions/runs/${runId}/jobs?per_page=100`, "jobs");
        },
    };
}

function search(env) {
    const input = { repository: env.REPOSITORY ?? "", sha: env.SHA ?? "" };
    const { verified, reason } = findProof(input, cliDependencies());

    console.log(verified
        ? `::notice::The full verification is not repeated. ${reason}.`
        : `::notice::The full verification runs, because ${reason}.`);

    if (env.GITHUB_OUTPUT) {
        appendFileSync(env.GITHUB_OUTPUT, `verified=${verified}\n`);
    }
}

function gate(env) {
    const results = { verification: env.VERIFICATION, search: env.SEARCH, verified: env.VERIFIED };

    if (!mayPublish(results)) {
        console.log(`::error::Nothing proves this commit, so nothing is published. ${JSON.stringify(results)}`);

        process.exitCode = 1;
    }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
    const commands = { search, gate };

    commands[process.argv[2]](process.env);
}
