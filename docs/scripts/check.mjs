import { spawnSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, extname, join, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import YAML from "yaml";
import { runBrowserChecks } from "./browser-checks.mjs";
import { collectScriptHashes } from "./csp.mjs";

const docsRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const repoRoot = resolve(docsRoot, "..");
const dist = join(docsRoot, "dist");
const contentRoot = join(docsRoot, "src", "content", "docs");
const basePath = "/docs/runtime";
const statuses = new Set(["available", "experimental", "planned"]);

const failures = [];
let checks = 0;
let reported = 0;

function fail(message) {
    failures.push(message);
}

// pass reports a check as failed when anything failed since the previous report.
function pass(label, detail) {
    const outcome = failures.length > reported ? "not ok" : "ok";

    checks++;
    reported = failures.length;
    console.log(`${outcome} ${checks} - ${label}${detail ? ` (${detail})` : ""}`);
}

function walk(directory, filter) {
    const files = [];

    for (const entry of readdirSync(directory, { withFileTypes: true })) {
        const full = join(directory, entry.name);

        if (entry.isDirectory()) {
            if (entry.name === "node_modules" || entry.name === ".astro") {
                continue;
            }

            files.push(...walk(full, filter));
        } else if (filter(full)) {
            files.push(full);
        }
    }

    return files;
}

function checkFrontmatter() {
    const pages = walk(contentRoot, (file) => /\.(md|mdx)$/.test(file));

    for (const file of pages) {
        const source = readFileSync(file, "utf8");
        const match = /^---\r?\n([\s\S]*?)\r?\n---/.exec(source);

        if (!match) {
            fail(`frontmatter: ${relative(repoRoot, file)} has no frontmatter`);
            continue;
        }

        let data;

        try {
            data = YAML.parse(match[1]) ?? {};
        } catch (error) {
            fail(`frontmatter: ${relative(repoRoot, file)} is not valid YAML: ${error.message}`);
            continue;
        }

        if (typeof data.description !== "string" || data.description.trim() === "") {
            fail(`frontmatter: ${relative(repoRoot, file)} has no description`);
        }

        if (!statuses.has(data.status)) {
            fail(`frontmatter: ${relative(repoRoot, file)} has status ${JSON.stringify(data.status)}`);
        }

        if (typeof data.title !== "string" || data.title.trim() === "") {
            fail(`frontmatter: ${relative(repoRoot, file)} has no title`);
        }
    }

    pass("every page has a title, description, and status", `${pages.length} pages`);

    let badgePages = 0;

    for (const file of pages) {
        const relativePath = relative(contentRoot, file).split(sep).join("/").replace(/\.(md|mdx)$/, "");
        const slug = relativePath === "index" ? "" : relativePath.replace(/\/index$/, "");
        const built = join(dist, slug === "" ? "index.html" : join(slug, "index.html"));

        if (!existsSync(built)) {
            fail(`status: ${relativePath} has no built page`);
            continue;
        }

        const data = YAML.parse(/^---\r?\n([\s\S]*?)\r?\n---/.exec(readFileSync(file, "utf8"))[1]);
        const html = readFileSync(built, "utf8");

        if (slug === "") {
            continue;
        }

        badgePages++;

        if (!html.includes(`class="page-status" data-status="${data.status}"`)) {
            fail(`status: ${relativePath} does not show its status badge on the page`);
        }

        if (data.status !== "available") {
            const anchor = html.indexOf(`<a href="${basePath}/${slug}"`);

            if (anchor < 0 || !html.slice(anchor, anchor + 500).includes(`status-badge status-${data.status}`)) {
                fail(`status: ${relativePath} does not show its status badge in the sidebar`);
            }
        }
    }

    pass("every page shows its status badge, and the sidebar shows it when the status is not available", `${badgePages} pages`);
}

function checkCliFences(manifestPath) {
    const manifest = JSON.parse(readFileSync(manifestPath, "utf8"));
    const pages = walk(contentRoot, (file) => /\.(md|mdx)$/.test(file));
    let count = 0;

    for (const file of pages) {
        if (relative(contentRoot, file).startsWith(`reference${sep}cli${sep}`)) {
            continue;
        }

        const lines = readFileSync(file, "utf8").replaceAll("\r\n", "\n").split("\n");

        for (let index = 0; index < lines.length; index++) {
            if (!/^```cli\s*$/.test(lines[index])) {
                continue;
            }

            const start = index + 1;
            const content = [];

            index++;

            while (index < lines.length && !lines[index].startsWith("```")) {
                content.push(lines[index]);
                index++;
            }

            count++;

            for (const problem of validateCommand(content.join("\n"), manifest)) {
                fail(`cli fence: ${relative(repoRoot, file)}:${start}: ${problem}`);
            }
        }
    }

    pass("every cli example uses a real command and its flags", `${count} examples`);
}

function validateCommand(content, manifest) {
    const problems = [];
    const lines = content.split("\n").map((line) => line.trim()).filter((line) => line !== "" && !line.startsWith("#"));

    if (lines.length !== 1) {
        return ["a cli example holds exactly one command"];
    }

    const tokens = lines[0].match(/"[^"]*"|'[^']*'|\S+/g) ?? [];

    if (tokens[0] !== "runtime") {
        return ["a cli example starts with runtime"];
    }

    let commandPath = "";
    let command = null;
    const globalFlags = manifest.globalFlags ?? [];

    for (let index = 1; index < tokens.length; index++) {
        const token = tokens[index];
        const flags = [...globalFlags, ...(command?.flags ?? [])];
        const inherited = command?.inherited ?? [];

        if (token === "--help" || token === "-h") {
            continue;
        }

        if (token.startsWith("--")) {
            const [name, inline] = token.slice(2).split("=");
            const flag = findFlag(flags, inherited, name, null);

            if (!flag) {
                problems.push(`unknown flag --${name} for runtime ${commandPath || "(root)"}`.replace(" for runtime (root)", ""));
                continue;
            }

            if (flag.type !== "bool" && inline === undefined) {
                if (index + 1 >= tokens.length) {
                    problems.push(`flag --${name} needs a value`);
                } else {
                    index++;
                }
            }

            continue;
        }

        if (token.startsWith("-") && token.length > 1) {
            const shorthand = token[1];
            const flag = findFlag(flags, inherited, null, shorthand);

            if (!flag) {
                problems.push(`unknown flag -${shorthand} for runtime ${commandPath || "(root)"}`.replace(" for runtime (root)", ""));
                continue;
            }

            if (flag.type !== "bool" && token.length === 2) {
                if (index + 1 >= tokens.length) {
                    problems.push(`flag -${shorthand} needs a value`);
                } else {
                    index++;
                }
            }

            continue;
        }

        const candidate = commandPath === "" ? token : `${commandPath} ${token}`;

        if (manifest.commands[candidate]) {
            commandPath = candidate;
            command = manifest.commands[candidate];
        }
    }

    return problems;
}

function findFlag(flags, inherited, name, shorthand) {
    const all = [...flags, ...inherited];

    return all.find((flag) => (name !== null ? flag.name === name : flag.shorthand === shorthand));
}

function checkGeneratedLanguages() {
    const output = spawnSync(
        process.platform === "win32" ? "go.exe" : "go",
        ["run", "./cmd/doccheck", "-openapi", "api/openapi.yaml", "-root", "docs/src/content/docs"],
        { cwd: repoRoot, encoding: "utf8" },
    );

    if (output.status !== 0) {
        for (const line of `${output.stdout}\n${output.stderr}`.split("\n").filter((line) => line.trim() !== "")) {
            fail(`examples: ${line}`);
        }

        return;
    }

    const detail = /Checked (\d+)/.exec(output.stdout)?.[1] ?? "";

    pass("api and runtime-config examples match the OpenAPI schemas", `${detail} examples`);
}

function htmlFiles(directory) {
    if (!existsSync(directory)) {
        return [];
    }

    return walk(directory, (file) => file.endsWith(".html"));
}

function decodeEntities(text) {
    return text
        .replaceAll("&amp;", "&")
        .replaceAll("&lt;", "<")
        .replaceAll("&gt;", ">")
        .replaceAll("&quot;", '"')
        .replaceAll("&#39;", "'")
        .replaceAll("&#x27;", "'");
}

function checkLinks() {
    const files = htmlFiles(dist);
    const idCache = new Map();
    let links = 0;

    function idsOf(file) {
        if (!idCache.has(file)) {
            const ids = new Set();
            const html = readFileSync(file, "utf8");

            for (const match of html.matchAll(/\bid="([^"]+)"/g)) {
                ids.add(decodeEntities(match[1]));
            }

            idCache.set(file, ids);
        }

        return idCache.get(file);
    }

    for (const file of files) {
        const html = readFileSync(file, "utf8");
        const pageRelative = relative(dist, file).split(sep).join("/");
        const pageUrl = new URL(`${basePath}/${pageRelative.replace(/index\.html$/, "")}`, "https://docs.local");

        for (const match of html.matchAll(/<a\b[^>]*?\bhref="([^"]*)"/g)) {
            const raw = decodeEntities(match[1]);

            if (
                raw === "" ||
                raw.startsWith("mailto:") ||
                raw.startsWith("tel:") ||
                raw.startsWith("javascript:")
            ) {
                continue;
            }

            if (/^[a-z][a-z0-9+.-]*:/i.test(raw) && !raw.startsWith("https://docs.local")) {
                continue;
            }

            links++;

            let url;

            try {
                url = new URL(raw, pageUrl);
            } catch {
                fail(`links: ${pageRelative} has an unparseable link ${raw}`);
                continue;
            }

            if (url.origin !== "https://docs.local") {
                continue;
            }

            if (!url.pathname.startsWith(basePath)) {
                fail(`links: ${pageRelative} links outside the base path: ${raw}`);
                continue;
            }

            const target = resolveTarget(url.pathname);

            if (!target) {
                fail(`links: ${pageRelative} links to a missing page: ${raw}`);
                continue;
            }

            if (url.hash !== "" && extname(target) === ".html") {
                const fragment = decodeURIComponent(url.hash.slice(1));
                const ids = idsOf(target);

                if (fragment !== "" && !ids.has(fragment)) {
                    fail(`links: ${pageRelative} links to a missing anchor: ${raw}`);
                }
            }
        }
    }

    pass("internal links and anchors resolve", `${links} links in ${files.length} pages`);
}

function resolveTarget(pathname) {
    let relativePath = decodeURIComponent(pathname.slice(basePath.length));

    if (relativePath === "" || relativePath === "/") {
        relativePath = "/index.html";
    }

    const candidate = resolve(join(dist, relativePath));

    if (!candidate.startsWith(resolve(dist))) {
        return null;
    }

    if (existsSync(candidate)) {
        if (statSync(candidate).isDirectory()) {
            const indexFile = join(candidate, "index.html");

            return existsSync(indexFile) ? indexFile : null;
        }

        return candidate;
    }

    return null;
}

function checkCsp() {
    const cspPath = join(dist, "csp.json");

    if (!existsSync(cspPath)) {
        fail("csp: dist/csp.json is missing");
        return;
    }

    const recorded = JSON.parse(readFileSync(cspPath, "utf8"));
    const actual = collectScriptHashes(dist);

    if (!Array.isArray(recorded.scripts)) {
        fail("csp: dist/csp.json has no scripts array");
        return;
    }

    if (JSON.stringify(recorded.scripts) !== JSON.stringify(actual)) {
        fail("csp: dist/csp.json does not match the inline scripts in the built pages");
        return;
    }

    for (const hash of recorded.scripts) {
        if (!/^sha256-[A-Za-z0-9+/]+=*$/.test(hash)) {
            fail(`csp: ${hash} is not a sha256 hash`);
        }
    }

    pass("csp.json lists every inline script hash", `${recorded.scripts.length} hashes`);
}

function checkForeignRequests() {
    const files = htmlFiles(dist);
    const problems = [];
    const resourcePattern = /<(script|img|iframe|source|video|audio|embed|object)\b[^>]*?\b(?:src|srcset|data)="((?:https?:)?\/\/[^"]+)"/gi;
    const linkPattern = /<link\b[^>]*>/gi;

    for (const file of files) {
        const html = readFileSync(file, "utf8");
        const page = relative(dist, file);

        for (const match of html.matchAll(resourcePattern)) {
            problems.push(`${page}: ${match[1]} loads ${match[2]}`);
        }

        for (const match of html.matchAll(linkPattern)) {
            const tag = match[0];
            const rel = /\brel="([^"]+)"/i.exec(tag)?.[1]?.toLowerCase() ?? "";

            if (!/\b(stylesheet|preload|modulepreload|icon|manifest|prefetch|preconnect|dns-prefetch)\b/.test(rel)) {
                continue;
            }

            const href = /\bhref="([^"]+)"/i.exec(tag)?.[1] ?? "";

            if (/^(https?:)?\/\//i.test(href)) {
                problems.push(`${page}: link ${rel} loads ${href}`);
            }
        }
    }

    for (const file of walk(dist, (file) => file.endsWith(".css"))) {
        const css = readFileSync(file, "utf8");

        for (const match of css.matchAll(/url\(\s*["']?((?:https?:)?\/\/[^)"']+)/g)) {
            problems.push(`${relative(dist, file)}: stylesheet loads ${match[1]}`);
        }

        for (const match of css.matchAll(/@import\s+["']((?:https?:)?\/\/[^"']+)/g)) {
            problems.push(`${relative(dist, file)}: stylesheet imports ${match[1]}`);
        }
    }

    for (const problem of problems) {
        fail(`foreign request: ${problem}`);
    }

    if (problems.length === 0) {
        pass("built pages request nothing from another host");
    }
}

function checkContractFiles() {
    for (const required of ["index.html", "404.html", "csp.json"]) {
        if (!existsSync(join(dist, required))) {
            fail(`contract: dist/${required} is missing`);
        }
    }

    if (existsSync(join(dist, "index.html"))) {
        pass("dist holds index.html, 404.html, and csp.json");
    }
}

async function main() {
    if (!existsSync(join(dist, "index.html"))) {
        console.error("docs/dist is missing. Run pnpm -C docs build first.");
        process.exit(1);
    }

    checkContractFiles();
    checkFrontmatter();
    checkCliFences(join(docsRoot, ".generated", "cli.json"));
    checkGeneratedLanguages();
    checkCsp();
    checkLinks();
    checkForeignRequests();

    const browserResult = await runBrowserChecks(dist);

    for (const message of browserResult.failures) {
        fail(`browser: ${message}`);
    }

    if (browserResult.failures.length === 0) {
        pass("accessibility, overflow, console, and search checks pass in both themes", `${browserResult.checks} browser checks`);
    }

    if (failures.length > 0) {
        console.error(`\n${failures.length} documentation check(s) failed:`);

        for (const message of failures) {
            console.error(`  - ${message}`);
        }

        process.exit(1);
    }

    console.log(`\nAll ${checks} documentation checks passed.`);
}

await main();
