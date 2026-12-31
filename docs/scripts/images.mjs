import { createHash } from "node:crypto";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

const pattern = /url\(\s*(?:"(data:image\/svg\+xml[^"]*)"|'(data:image\/svg\+xml[^']*)'|(data:image\/svg\+xml[^)\s]*))\s*\)/g;

/**
 * Moves images that style sheets embed as data addresses into files beside them. Starlight and Pagefind embed their
 * icons, and the website's content security policy allows images from its own address only.
 */
export function extractImages(distDirectory) {
    let count = 0;

    for (const name of readdirSync(distDirectory, { recursive: true })) {
        if (!name.endsWith(".css")) {
            continue;
        }

        const file = join(distDirectory, name);
        const source = readFileSync(file, "utf8");
        const result = source.replace(pattern, (match, double, single, bare) => {
            const address = double ?? single ?? bare;
            const comma = address.indexOf(",");
            const encoded = address.slice(comma + 1).replace(/\\(["'])/g, "$1");
            const base64 = address.slice(0, comma).endsWith(";base64");
            const image = base64 ? Buffer.from(encoded, "base64") : Buffer.from(decodeURIComponent(encoded));
            const target = `icon.${createHash("sha256").update(image).digest("hex").slice(0, 12)}.svg`;

            writeFileSync(join(dirname(file), target), image);

            count++;

            return `url(${target})`;
        });

        if (result !== source) {
            writeFileSync(file, result);
        }
    }

    return count;
}
