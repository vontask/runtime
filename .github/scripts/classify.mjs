// Classifies CI jobs for a workflow event. On main, the base for each category is the
// last commit verified for that category, so a green run covers every commit before it.

import { execFileSync } from "node:child_process";
import { appendFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const MARKER_STEP = "Classify changed paths from verified bases";
export const MAX_RUNS = 50;
export const HISTORY_DEPTH = 100;

export const CODE_JOBS = [
    "lint",
    "examples (ubuntu-24.04)",
    "integration",
    "e2e",
    "web",
    "containers (server)",
    "containers (agent)",
    "containers (updater)",
];
export const WINDOWS_JOBS = ["unit (windows-2025)"];
export const DOCS_JOBS = ["docs"];

export function isDocumentationPath(path) {
    return path.startsWith("docs/") || path.startsWith("+docs/") || path.endsWith(".md") || path.endsWith(".mdx");
}

export function isWebPath(path) {
    return path.startsWith("web/") || path.startsWith("sdk/dashboard/");
}

export function pathCategories(paths) {
    const categories = { code: false, docs: false, windows: false };

    for (const path of paths) {
        if (isDocumentationPath(path)) {
            categories.docs = true;

            continue;
        }

        categories.code = true;

        if (!isWebPath(path)) {
            categories.windows = true;
        }
    }

    return categories;
}

// A push to main that changes code runs every job. The documentation includes a reference generated from the code, and
// a release relies on the run only when no job was skipped.
export function classifyPaths(paths, eventName) {
    const categories = pathCategories(paths);

    if (eventName === "push" && categories.code) {
        categories.docs = true;
        categories.windows = true;
    }

    return categories;
}

// runVerifiedCategories reports the categories a successful main push run verified.
// A run using the current classification verified every category, including skipped
// jobs, because its skipped jobs rest on a verified base. Older runs verified a
// category only when its jobs actually succeeded; an old skipped job proves nothing.
export function runVerifiedCategories(jobs) {
    const changes = jobs.find(job => job.name === "changes");
    const currentScheme = changes?.conclusion === "success" &&
        (changes.steps ?? []).some(step => step.name === MARKER_STEP);

    if (currentScheme) {
        return new Set(["code", "windows", "docs"]);
    }

    const verified = new Set();
    const families = {
        code: CODE_JOBS,
        windows: WINDOWS_JOBS,
        docs: DOCS_JOBS,
    };

    for (const [category, names] of Object.entries(families)) {
        const matching = jobs.filter(job =>
            names.includes(job.name) || (category === "code" && job.name === "containers")
        );

        if (matching.length > 0 && matching.every(job => job.conclusion === "success")) {
            verified.add(category);
        }
    }

    return verified;
}

export function selectBases(runs, { isAncestor, loadJobs, maxRuns = MAX_RUNS }) {
    const bases = { code: null, docs: null, windows: null };
    let inspected = 0;

    for (const run of runs) {
        if (inspected >= maxRuns || Object.values(bases).every(Boolean)) {
            break;
        }

        inspected++;

        if (!isAncestor(run.headSha)) {
            continue;
        }

        const verified = runVerifiedCategories(loadJobs(run.id));

        for (const category of Object.keys(bases)) {
            if (bases[category] === null && verified.has(category)) {
                bases[category] = run.headSha;
            }
        }
    }

    return bases;
}

export function classifyFromBases(bases, { eventName, changedPaths }) {
    if (Object.values(bases).some(base => !base)) {
        return null;
    }

    const categories = { code: false, docs: false, windows: false };

    for (const category of Object.keys(categories)) {
        let paths;

        try {
            paths = changedPaths(bases[category]);
        } catch {
            return null;
        }

        if (!paths || paths.length === 0) {
            return null;
        }

        categories[category] = pathCategories(paths)[category];
    }

    if (eventName === "push" && categories.code) {
        categories.docs = true;
        categories.windows = true;
    }

    return categories;
}

export function requiredJobs(categories) {
    const required = ["changes"];

    if (categories.code) {
        required.push(...CODE_JOBS);
    }

    if (categories.docs) {
        required.push(...DOCS_JOBS);
    }

    if (categories.windows) {
        required.push(...WINDOWS_JOBS);
    }

    return required;
}

function classifyRange(baseSha, headSha, eventName, deps) {
    const all = { code: true, docs: true, windows: true };

    if (!baseSha || /^0+$/.test(baseSha)) {
        return all;
    }

    try {
        deps.fetchBase?.(baseSha);

        const paths = deps.diffPaths(baseSha, headSha);

        if (!paths || paths.length === 0) {
            return all;
        }

        return classifyPaths(paths, eventName);
    } catch {
        return all;
    }
}

export function planChanges(input, deps) {
    const all = { code: true, docs: true, windows: true };
    const { eventName, full, ref, sha, baseSha, repository } = input;

    if (full === true || full === "true" || eventName === "workflow_call") {
        return { ...all, verified: false };
    }

    if (eventName === "pull_request") {
        return { ...classifyRange(baseSha, sha, eventName, deps), verified: false };
    }

    if (eventName !== "push") {
        return { ...all, verified: false };
    }

    if (ref !== "refs/heads/main") {
        return { ...classifyRange(baseSha, sha, eventName, deps), verified: false };
    }

    let bases;

    try {
        deps.fetchHistory?.(sha);

        const runs = deps.listSuccessfulMainRuns(repository).filter(run => run.headSha !== sha);

        bases = selectBases(runs, {
            isAncestor: candidate => deps.isAncestor(candidate, sha),
            loadJobs: runId => deps.loadJobs(repository, runId),
            maxRuns: MAX_RUNS,
        });
    } catch {
        deps.warn?.("Could not read main verification history; running full verification.");

        return { ...all, verified: false };
    }

    if (Object.values(bases).some(base => !base)) {
        deps.warn?.("No verified main commit was found for every category; running full verification.");

        return { ...all, verified: false };
    }

    const categories = classifyFromBases(bases, {
        eventName,
        changedPaths: base => deps.diffPaths(base, sha),
    });

    if (!categories) {
        deps.warn?.("Could not classify changes from verified main bases; running full verification.");

        return { ...all, verified: false };
    }

    let verified = false;

    if (deps.checkPullRequestVerified) {
        try {
            verified = deps.checkPullRequestVerified({
                repository,
                sha,
                required: requiredJobs(categories),
            });
        } catch {
            deps.warn?.("Could not read pull request checks for this commit; running full verification.");
        }
    }

    return { ...categories, verified };
}

function git(args) {
    return execFileSync("git", args, {
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
    }).trim();
}

function ghJson(endpoint) {
    const output = execFileSync("gh", ["api", endpoint], {
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
    });

    return JSON.parse(output);
}

function cliDependencies() {
    return {
        fetchHistory(sha) {
            git(["fetch", "--no-tags", `--depth=${HISTORY_DEPTH}`, "origin", sha]);
        },
        fetchBase(baseSha) {
            git(["fetch", "--no-tags", "--depth=1", "origin", baseSha]);
        },
        diffPaths(base, head) {
            return git(["diff", "--name-only", base, head]).split(/\r?\n/).filter(Boolean);
        },
        isAncestor(candidate, head) {
            try {
                git(["cat-file", "-e", `${candidate}^{commit}`]);
                execFileSync("git", ["merge-base", "--is-ancestor", candidate, head], { stdio: "ignore" });

                return true;
            } catch {
                return false;
            }
        },
        listSuccessfulMainRuns(repository) {
            const payload = ghJson(
                `repos/${repository}/actions/workflows/ci.yml/runs?branch=main&event=push&status=success&per_page=100`,
            );

            return (payload.workflow_runs ?? [])
                .filter(run => run.conclusion === "success" && run.path === ".github/workflows/ci.yml")
                .map(run => ({ id: run.id, headSha: run.head_sha }));
        },
        loadJobs(repository, runId) {
            const payload = ghJson(`repos/${repository}/actions/runs/${runId}/jobs?per_page=100`);
            const jobs = payload.jobs ?? [];

            if (typeof payload.total_count === "number" && payload.total_count > jobs.length) {
                throw new Error("run has more jobs than the bounded response");
            }

            return jobs;
        },
        checkPullRequestVerified({ repository, sha, required }) {
            const query = `event=pull_request&head_sha=${sha}&status=success&per_page=20`;
            const payload = ghJson(`repos/${repository}/actions/workflows/ci.yml/runs?${query}`);

            for (const run of payload.workflow_runs ?? []) {
                if (run.conclusion !== "success" || run.path !== ".github/workflows/ci.yml") {
                    continue;
                }

                const jobPayload = ghJson(`repos/${repository}/actions/runs/${run.id}/jobs?per_page=100`);
                const jobs = jobPayload.jobs ?? [];
                const succeeded = new Set(
                    jobs.filter(job => job.conclusion === "success").map(job => job.name),
                );

                if (required.every(name => succeeded.has(name))) {
                    return true;
                }
            }

            return false;
        },
        warn(message) {
            console.log(`::warning::${message}`);
        },
    };
}

function main() {
    const env = process.env;
    const replay = env.REPLAY === "1" || env.REPLAY === "true";
    const input = {
        eventName: env.EVENT_NAME ?? "",
        full: env.FULL === "true",
        ref: env.REF ?? "",
        sha: env.SHA ?? "",
        baseSha: env.BASE_SHA ?? "",
        repository: env.REPOSITORY ?? "",
    };
    const result = planChanges(input, cliDependencies());

    if (replay) {
        console.log(JSON.stringify({ sha: input.sha, ...result }, null, 2));

        return;
    }

    const output = [
        `code=${result.code}`,
        `docs=${result.docs}`,
        `windows=${result.windows}`,
        `verified=${result.verified}`,
    ].join("\n");

    if (env.GITHUB_OUTPUT) {
        appendFileSync(env.GITHUB_OUTPUT, `${output}\n`);
    } else {
        console.log(output);
    }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
    main();
}
