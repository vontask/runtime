import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { writeCsp } from "./csp.mjs";
import { extractImages } from "./images.mjs";

const docsRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const repoRoot = resolve(docsRoot, "..");

function run(command, args, cwd) {
    const result = spawnSync(command, args, { cwd, stdio: "inherit" });

    if (result.error) {
        console.error(result.error.message);
        process.exit(1);
    }

    if (result.status !== 0) {
        process.exit(result.status ?? 1);
    }
}

// Generated pages are created for every build and never committed.
run(
    process.platform === "win32" ? "go.exe" : "go",
    [
        "run",
        "./cmd/docgen",
        "-out",
        "docs/src/content/docs/reference/cli",
        "-manifest",
        "docs/.generated/cli.json",
        "-reference",
        "docs/src/content/docs/reference",
    ],
    repoRoot,
);

const astroBin = join(docsRoot, "node_modules", "astro", "bin", "astro.mjs");

if (!existsSync(astroBin)) {
    console.error("Astro is not installed. Run pnpm -C docs install --frozen-lockfile first.");
    process.exit(1);
}

run(process.execPath, [astroBin, "build"], docsRoot);

const images = extractImages(join(docsRoot, "dist"));
const scripts = writeCsp(join(docsRoot, "dist"));

console.log(`Moved ${images} embedded images into files.`);
console.log(`Wrote dist/csp.json with ${scripts.length} inline script hashes.`);
