import {copyFileSync, mkdirSync, readFileSync, writeFileSync} from "node:fs";
import {dirname, join} from "node:path";
import {fileURLToPath} from "node:url";

import ts from "typescript";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const read = name => readFileSync(join(root, name), "utf8");
const options = {
    target: ts.ScriptTarget.ES2023,
    module: ts.ModuleKind.ESNext,
    verbatimModuleSyntax: true,
    removeComments: false,
};
const compile = name => ts.transpileModule(read(name), {compilerOptions: options, fileName: name}).outputText;

const protocol = compile("src/protocol.ts");
let client = compile("src/index.ts");

client = client.replace(/^import\s*\{[\s\S]*?\}\s*from\s*"\.\/protocol\.ts";[^\n]*\n?/m, "");
client = client.replace(/^export\s*\{[\s\S]*?\}\s*from\s*"\.\/protocol\.ts";[^\n]*\n?/m, "");

if (client.includes("./protocol.ts")) {
    throw new Error("The SDK bundle still refers to protocol.ts outside the single module.");
}

const banner = "/* Experimental Runtime dashboard SDK, protocol v0alpha1. No compatibility guarantee. */\n";
const bundle = `${banner}${protocol.trimEnd()}\n\n${client.trimEnd()}\n`;
const output = join(root, "dist");

mkdirSync(output, {recursive: true});
writeFileSync(join(output, "runtime-extension.js"), bundle, "utf8");
copyFileSync(join(root, "styles/runtime-extension.css"), join(output, "runtime-extension.css"));
