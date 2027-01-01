import {copyFileSync, mkdirSync, readFileSync, readdirSync, rmSync} from "node:fs";
import {dirname, join, resolve} from "node:path";
import {fileURLToPath} from "node:url";
import {spawnSync} from "node:child_process";

const here = dirname(fileURLToPath(import.meta.url));
const examples = resolve(here, "..");
const root = resolve(examples, "..", "..");
const dist = join(examples, "dist");

function run(command, args, options = {}) {
    const result = spawnSync(command, args, {
        cwd: options.cwd ?? root,
        env: options.env ?? process.env,
        stdio: "inherit",
        shell: process.platform === "win32" && command === "pnpm",
    });

    if (result.error) {
        throw result.error;
    }

    if (result.status !== 0) {
        throw new Error(`${command} ${args.join(" ")} exited with status ${result.status}`);
    }
}

function manifests() {
    const found = [];
    for (const entry of readdirSync(examples, {withFileTypes: true})) {
        if (!entry.isDirectory() || entry.name === "dist" || entry.name === "scripts") {
            continue;
        }

        const directory = join(examples, entry.name);
        const manifest = JSON.parse(readFileSync(join(directory, "manifest.json"), "utf8"));
        found.push({directory, name: entry.name, manifest});
    }

    return found.sort((left, right) => left.name.localeCompare(right.name));
}

run("pnpm", ["-C", "sdk/dashboard", "build"]);

const sdk = join(root, "sdk", "dashboard", "dist");
rmSync(dist, {recursive: true, force: true});
mkdirSync(dist, {recursive: true});

for (const {directory, name, manifest} of manifests()) {
    if (manifest.kind === "plugin" && manifest.backend !== undefined) {
        const backend = join(directory, "backend");
        copyFileSync(join(sdk, "runtime-extension.js"), join(directory, "dashboard", "runtime-extension.js"));
        copyFileSync(join(sdk, "runtime-extension.css"), join(directory, "dashboard", "runtime-extension.css"));
        run("go", ["build", "-trimpath", "-buildmode=c-shared", "-o", "plugin.wasm", "."], {
            cwd: backend,
            env: {...process.env, GOOS: "wasip1", GOARCH: "wasm"},
        });
    }

    const target = join(dist, `${name}.vrpkg`);
    run("go", ["run", "./cmd/runtime", "extension", "pack", directory, "--file", target]);
}
