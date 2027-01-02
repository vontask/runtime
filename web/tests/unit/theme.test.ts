// @vitest-environment node
import {readdirSync, readFileSync} from "node:fs";
import {join} from "node:path";

import {describe, expect, it} from "vitest";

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
            expect(value, name).toMatch(/^(oklch\(from var\(--azure\) [\d.]+ [\d.]+ h\)|var\(--azure\))$/);
        }
    }
});

it("allows no other hue except those of a warning, a failure, an added line, and an application's output", () => {
    const tinted = [...styles.matchAll(/--([a-z-]+): oklch\([\d.]+ ([\d.]+) /g)]
        .filter(([, , chroma]) => Number(chroma) > 0.012)
        .map(([, name]) => name!)
        .filter(name => !/^(warn|fail|gain)(-fill|-wash)?$|^ansi-(red|green|yellow|magenta|cyan)$/.test(name));

    expect(tinted).toEqual([]);
});

it("keeps every colour in the style sheet", () => {
    const literal = /#[0-9a-f]{6}\b|(?:oklch|rgba?|hsla?)\(/i;

    const offenders = readdirSync("src", {recursive: true, encoding: "utf8"})
        .filter(path => /\.tsx?$/.test(path) && literal.test(readFileSync(join("src", path), "utf8")));

    expect(offenders).toEqual([]);
});

describe("the colours of an application's output", () => {
    const NAMES = ["red", "green", "yellow", "blue", "magenta", "cyan"].map(name => `ansi-${name}`);

    /** Linear red, green, and blue. */
    type Light = readonly [number, number, number];

    function convertColour(lightness: number, chroma: number, hue: number): Light {
        const [a, b] = [chroma * Math.cos(hue * Math.PI / 180), chroma * Math.sin(hue * Math.PI / 180)];
        const long = (lightness + 0.3963377774 * a + 0.2158037573 * b) ** 3;
        const medium = (lightness - 0.1055613458 * a - 0.0638541728 * b) ** 3;
        const short = (lightness - 0.0894841775 * a - 1.291485548 * b) ** 3;

        const channels = [
            4.0767416621 * long - 3.3077115913 * medium + 0.2309699292 * short,
            -1.2684380046 * long + 2.6097574011 * medium - 0.3413193965 * short,
            -0.0041960863 * long - 0.7034186147 * medium + 1.707614701 * short,
        ];

        return channels.map(channel => Math.min(1, Math.max(0, channel))) as unknown as Light;
    }

    /** The hue of #007fff. */
    const AZURE = 256.7;

    function readColour(name: string, theme: number): Light {
        const value = readTokens(name)[theme]!;
        const [lightness, chroma, hue] = value.replace("from var(--azure)", "").match(/[\d.]+|\bh\b/g)!;

        return convertColour(Number(lightness), Number(chroma), hue === "h" ? AZURE : Number(hue));
    }

    function measureLuminance([red, green, blue]: Light): number {
        return 0.2126 * red + 0.7152 * green + 0.0722 * blue;
    }

    function contrast(left: Light, right: Light): number {
        const [low, high] = [measureLuminance(left), measureLuminance(right)].toSorted((one, two) => one - two);

        return (high! + 0.05) / (low! + 0.05);
    }

    it.each([["light", 0], ["dark", 1]] as const)("are legible in the %s theme", (_, theme) => {
        for (const name of NAMES) {
            expect(contrast(readColour(name, theme), readColour("sunk", theme)), name).toBeGreaterThanOrEqual(4.5);
        }
    });

    it("take their blue from azure", () => {
        for (const value of readTokens("ansi-blue")) {
            expect(value).toMatch(/^oklch\(from var\(--azure\) [\d.]+ [\d.]+ h\)$/);
        }
    });

    it("appear nowhere but in the output", () => {
        const users = readdirSync("src", {recursive: true, encoding: "utf8"})
            .filter(path => /\.tsx?$/.test(path) && /-ansi-/.test(readFileSync(join("src", path), "utf8")))
            .map(path => path.replaceAll("\\", "/"));

        expect(users).toEqual(["features/sessions/output-row.tsx"]);
    });
});
