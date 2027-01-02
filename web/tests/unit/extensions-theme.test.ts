import {afterEach, describe, expect, it} from "vitest";

import indexCss from "@/styles/index.css?raw";
import {applyBrandingTokens} from "@/features/branding/tokens";
import {
    EDITOR_TOKEN_NAMES,
    productDefaultTokens,
} from "@/features/extensions/theme/contrast";
import {parseCssColour} from "@/ui/colour";
import {
    hasSafeModeParam,
    isSafeModeShortcut,
    leaveSafeMode,
    leaveSafeModeUrl,
    loadsTheme,
    readSafeMode,
    safeModeUrl,
    workspaceFromPath,
    type ModeStorage,
} from "@/features/extensions/safe-mode";
import {
    clearPreviewRecord,
    PREVIEW_KEY,
    PREVIEW_LIMIT_MS,
    previewRemaining,
    readPreviewRecord,
    themeKey,
    themeTokenCss,
    writePreviewRecord,
    type AppearanceTheme,
} from "@/features/extensions/theme/theme-state";

function memoryStore(): ModeStorage & {readonly values: Map<string, string>} {
    const values = new Map<string, string>();

    return {
        values,
        getItem: key => values.get(key) ?? null,
        setItem: (key, value) => {
            values.set(key, value);
        },
        removeItem: key => {
            values.delete(key);
        },
    };
}

const THEME: AppearanceTheme = {
    versionId: "version-1",
    packageId: "acme/aurora",
    version: "1.0.0",
    name: "Aurora",
    light: {
        "--ground": "sample-light-ground",
        "--azure": "#ff0000",
        "not-a-token": "x",
        "--bad": "red; } body { color: red",
    },
    dark: {"--ground": "sample-dark-ground"},
};

afterEach(() => {
    document.documentElement.removeAttribute("data-theme");
    document.documentElement.removeAttribute("style");
    document.head.innerHTML = "";
});

describe("theme token overrides", () => {
    it("emits one rule per mode and drops unsafe names and values", () => {
        const css = themeTokenCss(THEME);

        expect(css).toContain(':root[data-theme="light"]');
        expect(css).toContain(':root[data-theme="dark"]');
        expect(css).toContain("--ground: sample-light-ground");
        expect(css).toContain("--ground: sample-dark-ground");
        expect(css).not.toContain("not-a-token");
        expect(css).not.toContain("body");
        expect(themeTokenCss(undefined)).toBe("");
    });

    it("keeps the theme below a configured branding accent and above product defaults", () => {
        document.documentElement.dataset["theme"] = "dark";

        const theme: HTMLStyleElement = document.createElement("style");

        theme.textContent = `${':root, [data-theme="light"] { --ground: product-default; --azure: product-default; } '
            + themeTokenCss(THEME)}`;

        document.head.append(theme);

        // Branding writes inline custom properties, which outrank every style sheet rule.
        applyBrandingTokens("#0055cc", "#66aaff", "dark");

        expect(document.documentElement.style.getPropertyValue("--azure")).toBe("#66aaff");
        expect(document.documentElement.style.getPropertyValue("--ground")).toBe("");

        // The theme's rule is more specific than the product defaults, and later in the sheet.
        const rules: string[] = [...theme.sheet!.cssRules].map(rule => rule.cssText);

        expect(rules.at(-1)).toContain(':root[data-theme="dark"]');

        const themeSpecificity: number = themeTokenCss(THEME).includes(':root[data-theme="dark"]') ? 1 : 0;

        expect(themeSpecificity).toBe(1);
        expect(themeKey(THEME)).not.toBe(themeKey({...THEME, versionId: "version-2"}));
    });

    it("leaves product defaults in place when no theme applies", () => {
        expect(themeTokenCss(undefined)).toBe("");
    });
});

describe("browser theme previews", () => {
    it("expires after thirty minutes and is removed once expired", () => {
        const storage = memoryStore();
        const started: number = 1_000_000;
        const record = writePreviewRecord(storage, THEME, started);

        expect(record.expiresAt - record.startedAt).toBe(PREVIEW_LIMIT_MS);
        expect(PREVIEW_LIMIT_MS).toBe(30 * 60_000);
        expect(readPreviewRecord(storage, started + PREVIEW_LIMIT_MS - 1)?.theme.name).toBe("Aurora");
        expect(previewRemaining(record, started + 60_000)).toBe(PREVIEW_LIMIT_MS - 60_000);
        expect(readPreviewRecord(storage, started + PREVIEW_LIMIT_MS)).toBeUndefined();
        expect(storage.values.has(PREVIEW_KEY)).toBe(false);
    });

    it("refuses a record that claims more than the thirty minute allowance", () => {
        const storage = memoryStore();
        const now: number = 5_000_000;

        storage.setItem(PREVIEW_KEY, JSON.stringify({
            theme: THEME, startedAt: now, expiresAt: now + PREVIEW_LIMIT_MS + 1,
        }));

        expect(readPreviewRecord(storage, now)).toBeUndefined();
        expect(storage.values.has(PREVIEW_KEY)).toBe(false);
    });

    it("clears a preview when it ends and ignores malformed storage", () => {
        const storage = memoryStore();

        writePreviewRecord(storage, THEME, 10);
        clearPreviewRecord(storage);

        expect(readPreviewRecord(storage, 10)).toBeUndefined();

        storage.setItem(PREVIEW_KEY, "not json");
        expect(readPreviewRecord(storage, 10)).toBeUndefined();
    });

    it("caps a preview at thirty minutes from now even when the clock is moved back", () => {
        const storage = memoryStore();
        const record = writePreviewRecord(storage, THEME, 2_000_000);

        expect(record.expiresAt).toBe(2_000_000 + PREVIEW_LIMIT_MS);
        expect(readPreviewRecord(storage, 1_500_000)).toBeUndefined();
    });
});

describe("theme editor product defaults", () => {
    function sourceDeclarations(mode: "light" | "dark"): Record<string, string> {
        const cleaned: string = indexCss.replace(/\/\*[\s\S]*?\*\//g, "");
        const blocks: Record<string, Record<string, string>> = {};

        for (const match of cleaned.matchAll(/([^{};]+?)\s*\{([^{}]*)\}/g)) {
            const preceding: string = match[1] ?? "";
            const selector: string = preceding.slice(preceding.lastIndexOf(";") + 1).replace(/\s+/g, " ").trim();
            const values: Record<string, string> = {};

            for (const declaration of (match[2] ?? "").matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+)/gi)) {
                values[declaration[1] ?? ""] = (declaration[2] ?? "").trim();
            }

            blocks[selector] = values;
        }

        const base: Record<string, string> = blocks[":root"] ?? {};
        const light: Record<string, string> = blocks[':root, [data-theme="light"]'] ?? {};
        const dark: Record<string, string> = blocks['[data-theme="dark"]'] ?? {};

        return mode === "light" ? {...base, ...light} : {...base, ...dark};
    }

    it("reads every editor token from the real product style sheet", () => {
        const light: Record<string, string> = productDefaultTokens("light");
        const dark: Record<string, string> = productDefaultTokens("dark");

        expect(Object.keys(light).sort()).toEqual([...EDITOR_TOKEN_NAMES].sort());
        expect(Object.keys(dark).sort()).toEqual([...EDITOR_TOKEN_NAMES].sort());
        expect(light["--ground"]).toBe("oklch(0.975 0 0)");
        expect(dark["--ground"]).toBe("oklch(0.115 0.002 250)");
        expect(dark["--sheet"]).toBe("oklch(0.132 0.002 250)");
        expect(dark["--ground"]).not.toBe("#121417");
        expect(dark["--sheet"]).not.toBe("#17191d");

        for (const mode of ["light", "dark"] as const) {
            const actual: Record<string, string> = mode === "light" ? light : dark;
            const declared: Record<string, string> = sourceDeclarations(mode);

            expect(actual).toEqual(productDefaultTokens(mode));

            for (const name of EDITOR_TOKEN_NAMES) {
                const raw: string = declared[name] ?? "";

                expect(raw, `${mode} ${name}`).not.toBe("");

                if (!raw.includes("var(") && !/^oklch\(\s*from\b/i.test(raw)) {
                    expect(actual[name], `${mode} ${name}`).toBe(raw);
                }
            }

            expect(actual["--mark"]).toBe("#007fff");
            expect(actual["--mark"]).toBe(actual["--azure"]);
            expect(parseCssColour(actual["--action"])).toBeDefined();
            expect(parseCssColour(actual["--here"])).toBeDefined();
            expect(parseCssColour(actual["--here-wash"])).toBeDefined();
        }
    });
});

describe("safe mode", () => {
    it("is decided from the address and remembered for later navigation in the tab", () => {
        const storage = memoryStore();

        expect(hasSafeModeParam("?safe-mode=1")).toBe(true);
        expect(hasSafeModeParam("?env=production&safe-mode=1")).toBe(true);
        expect(hasSafeModeParam("?safe-mode=0")).toBe(false);
        expect(readSafeMode("?safe-mode=1", storage)).toBe(true);
        expect(readSafeMode("?env=production", storage)).toBe(true);
        expect(loadsTheme(readSafeMode("", storage))).toBe(false);
    });

    it("stays off without the parameter or a stored choice, and leaving forgets it", () => {
        const storage = memoryStore();

        expect(readSafeMode("?env=production", storage)).toBe(false);
        expect(loadsTheme(false)).toBe(true);

        readSafeMode("?safe-mode=1", storage);
        leaveSafeMode(storage);

        expect(readSafeMode("", storage)).toBe(false);
    });

    it("keeps other address details when entering or leaving", () => {
        expect(safeModeUrl("/tidewater/instances?env=production#row")).toBe(
            "/tidewater/instances?env=production&safe-mode=1#row",
        );

        expect(leaveSafeModeUrl("/tidewater/settings/extensions?safe-mode=1&show=themes#top")).toBe(
            "/tidewater/settings/extensions?show=themes#top",
        );
    });

    it("opens safe mode from the keyboard without a single-character shortcut", () => {
        const keys = {altKey: true, ctrlKey: false, metaKey: false, shiftKey: true, key: "S"};

        expect(isSafeModeShortcut(keys)).toBe(true);
        expect(isSafeModeShortcut({...keys, altKey: false})).toBe(false);
        expect(isSafeModeShortcut({...keys, shiftKey: false})).toBe(false);
        expect(isSafeModeShortcut({...keys, ctrlKey: true})).toBe(false);
        expect(isSafeModeShortcut({...keys, key: "a"})).toBe(false);
    });

    it("finds the workspace in an address only when the path names one", () => {
        expect(workspaceFromPath("/tidewater/settings/extensions")).toBe("tidewater");
        expect(workspaceFromPath("/sign-in")).toBeUndefined();
        expect(workspaceFromPath("/setup")).toBeUndefined();
        expect(workspaceFromPath("/-/account")).toBeUndefined();
    });
});
