import {readdirSync, readFileSync} from "node:fs";
import {join} from "node:path";

import {expect, it} from "vitest";

const styles = readFileSync("src/styles/index.css", "utf8");

function readTokens(name: string): string[] {
    return [...styles.matchAll(new RegExp(`^\\s*--${name}: ([^;]+);`, "gm"))].map(match => match[1]!);
}

it("derives every accent from Vontask's azure", () => {
    expect(readTokens("azure")).toEqual(["#007fff"]);
    expect(readTokens("mark")).toEqual(["var(--azure)"]);
    expect(readFileSync("public/mark.svg", "utf8")).toContain("#007fff");

    for (const [name, themes] of [["action", 1], ["action-hover", 1], ["here", 2], ["here-wash", 2]] as const) {
        const values = readTokens(name);

        expect(values, name).toHaveLength(themes);

        for (const value of values) {
            expect(value, name).toMatch(/^oklch\(from var\(--azure\) [\d.]+ [\d.]+ h\)$/);
        }
    }
});

it("allows no other hue except those of a warning, a failure, and an added line", () => {
    const tinted = [...styles.matchAll(/--([a-z-]+): oklch\([\d.]+ ([\d.]+) /g)]
        .filter(([, , chroma]) => Number(chroma) > 0.012)
        .map(([, name]) => name!)
        .filter(name => !/^(warn|fail|gain)(-fill|-wash)?$/.test(name));

    expect(tinted).toEqual([]);
});

it("keeps every colour in the style sheet", () => {
    const literal = /#[0-9a-f]{6}\b|(?:oklch|rgba?|hsla?)\(/i;

    const offenders = readdirSync("src", {recursive: true, encoding: "utf8"})
        .filter(path => /\.tsx?$/.test(path) && literal.test(readFileSync(join("src", path), "utf8")));

    expect(offenders).toEqual([]);
});
