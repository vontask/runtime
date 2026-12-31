import { createHash } from "node:crypto";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

function htmlFiles(directory) {
    const files = [];

    for (const entry of readdirSync(directory, { withFileTypes: true })) {
        const full = join(directory, entry.name);

        if (entry.isDirectory()) {
            files.push(...htmlFiles(full));
        } else if (entry.name.endsWith(".html")) {
            files.push(full);
        }
    }

    return files;
}

/** Returns the hash of every inline script in every built page. */
export function collectScriptHashes(distDirectory) {
    const hashes = new Set();
    const pattern = /<script\b([^>]*)>([\s\S]*?)<\/script>/gi;

    for (const file of htmlFiles(distDirectory)) {
        const html = readFileSync(file, "utf8");

        for (const match of html.matchAll(pattern)) {
            const attributes = match[1];

            if (/\bsrc\s*=/i.test(attributes)) {
                continue;
            }

            const content = match[2];

            if (content.length === 0) {
                continue;
            }

            hashes.add(`sha256-${createHash("sha256").update(content, "utf8").digest("base64")}`);
        }
    }

    return [...hashes].sort();
}

/** Writes dist/csp.json with the hash of every inline script in every built page. */
export function writeCsp(distDirectory) {
    const scripts = collectScriptHashes(distDirectory);

    writeFileSync(join(distDirectory, "csp.json"), `${JSON.stringify({ scripts }, null, 2)}\n`);

    return scripts;
}
