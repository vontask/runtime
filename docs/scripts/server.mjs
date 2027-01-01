import { createReadStream, existsSync, readFileSync, statSync } from "node:fs";
import { createServer } from "node:http";
import { extname, join, normalize, sep } from "node:path";

const types = {
    ".css": "text/css; charset=utf-8",
    ".html": "text/html; charset=utf-8",
    ".ico": "image/x-icon",
    ".js": "text/javascript; charset=utf-8",
    ".json": "application/json; charset=utf-8",
    ".map": "application/json; charset=utf-8",
    ".pf_fragment": "application/octet-stream",
    ".pf_index": "application/octet-stream",
    ".pf_meta": "application/octet-stream",
    ".pf_pagefind": "application/wasm",
    ".png": "image/png",
    ".svg": "image/svg+xml",
    ".wasm": "application/wasm",
    ".woff2": "font/woff2",
    ".xml": "application/xml; charset=utf-8",
};

export const basePath = "/docs/runtime";

/** The website's content security policy for the documentation, so that the checks meet the same limits. */
function buildPolicy(root) {
    const { scripts } = JSON.parse(readFileSync(join(root, "csp.json"), "utf8"));
    const hashes = scripts.map((hash) => `'${hash}'`).join(" ");

    return [
        "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
        `script-src 'self' ${hashes} 'wasm-unsafe-eval'`,
        "style-src-attr 'unsafe-inline'",
    ].join("; ");
}

/** Serves a built site under its production base path and policy, as the website does. */
export function startServer(distDirectory, port = 0) {
    const root = normalize(distDirectory);
    const policy = buildPolicy(root);

    const server = createServer((request, response) => {
        const url = new URL(request.url ?? "/", "http://127.0.0.1");

        if (url.pathname !== basePath && !url.pathname.startsWith(`${basePath}/`)) {
            response.writeHead(404, { "content-type": "text/plain; charset=utf-8" });
            response.end("Not found");
            return;
        }

        let relative = decodeURIComponent(url.pathname.slice(basePath.length));

        if (relative === "" || relative === "/") {
            relative = "/index.html";
        }

        let file = normalize(join(root, relative));

        if (!file.startsWith(root + sep) && file !== root) {
            response.writeHead(400);
            response.end();
            return;
        }

        if (existsSync(file) && statSync(file).isDirectory()) {
            file = join(file, "index.html");
        }

        if (!existsSync(file) || !statSync(file).isFile()) {
            const fallback = join(root, relative.endsWith(".html") ? relative : "404.html");

            if (existsSync(fallback) && !extname(relative)) {
                response.writeHead(404, { "content-type": types[".html"], "content-security-policy": policy });
                createReadStream(fallback).pipe(response);
                return;
            }

            response.writeHead(404, { "content-type": "text/plain; charset=utf-8" });
            response.end("Not found");
            return;
        }

        response.writeHead(200, {
            "content-type": types[extname(file)] ?? "application/octet-stream",
            "cache-control": "no-store",
            "content-security-policy": policy,
        });
        createReadStream(file).pipe(response);
    });

    return new Promise((resolve) => {
        server.listen(port, "127.0.0.1", () => {
            const address = server.address();

            resolve({
                url: `http://127.0.0.1:${address.port}${basePath}`,
                close: () => new Promise((done) => server.close(done)),
            });
        });
    });
}
