import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import YAML from "yaml";

const source = fileURLToPath(new URL("../../api/openapi.yaml", import.meta.url));
const target = fileURLToPath(new URL("../.generated/openapi.yaml", import.meta.url));

/**
 * Writes the copy of the OpenAPI document that the reference is built from. Summaries become page titles there, so
 * their full stops are left out. Returns the path of the copy, relative to the documentation project.
 */
export function writeSchema() {
    const document = YAML.parse(readFileSync(source, "utf8"));

    for (const item of Object.values(document.paths)) {
        for (const operation of Object.values(item)) {
            if (typeof operation?.summary === "string") {
                operation.summary = operation.summary.replace(/\.$/, "");
            }
        }
    }

    mkdirSync(fileURLToPath(new URL("../.generated/", import.meta.url)), { recursive: true });
    writeFileSync(target, YAML.stringify(document, { aliasDuplicateObjects: false, lineWidth: 0 }));

    return ".generated/openapi.yaml";
}
