// @vitest-environment node
import {describe, expect, it} from "vitest";

import {resolveBranding} from "@/features/branding/branding";
import {
    adjustmentNote,
    contrastRatio,
    DEFAULT_ACCENT,
    deriveBrandingTokens,
    parseHex,
    tokenStyle,
    type BrandingTokens,
} from "@/features/branding/tokens";

const COLOURS = [DEFAULT_ACCENT, "#ffd400", "#e11d48", "#10b981", "#7c3aed", "#111827", "#f8fafc"];

describe("branding colour derivation", () => {
    it("uses the product azure by default", () => {
        expect(DEFAULT_ACCENT).toBe("#007fff");
        expect(parseHex(DEFAULT_ACCENT)).toEqual([0, 127, 255]);
        expect(parseHex("not a colour")).toBeUndefined();
    });

    it("leaves the style sheet defaults alone when no accent is chosen", () => {
        const tokens: BrandingTokens = deriveBrandingTokens(undefined, undefined);

        expect(tokens.light).toBeUndefined();
        expect(tokens.dark).toBeUndefined();
    });

    it.each(COLOURS)("derives readable tones for %s in both themes", colour => {
        const derived = deriveBrandingTokens(colour, colour);

        for (const [scheme, surface] of [["light", "#ffffff"], ["dark", "#080809"]] as const) {
            const tokens = derived[scheme]?.tokens;

            expect(tokens, scheme).toBeDefined();

            if (tokens === undefined) {
                continue;
            }

            expect(contrastRatio(tokens["--action"], tokens["--on-action"]), `${scheme} button`)
                .toBeGreaterThanOrEqual(4.5);

            expect(contrastRatio(tokens["--action-hover"], tokens["--on-action"]), `${scheme} hover`)
                .toBeGreaterThanOrEqual(4.5);

            expect(contrastRatio(tokens["--here"], surface), `${scheme} text on surface`).toBeGreaterThanOrEqual(4.5);

            expect(contrastRatio(tokens["--here"], tokens["--here-wash"]), `${scheme} text on wash`)
                .toBeGreaterThanOrEqual(4.5);

            for (const value of Object.values(tokens)) {
                expect(value).toMatch(/^#[0-9a-f]{6}$/);
            }
        }
    });

    it("keeps azure at full strength under a dark label", () => {
        const derived = deriveBrandingTokens("#007fff", "#007fff");

        expect(derived.light?.tokens["--action"]).toBe("#007fff");
        expect(derived.dark?.tokens["--action"]).toBe("#007fff");
        expect(derived.dark?.tokens["--here"]).toBe("#007fff");
        expect(derived.light?.actionAdjusted).toBe(false);
        expect(adjustmentNote("dark", derived.dark)).toBeUndefined();
        expect(adjustmentNote("light", derived.light)).toContain("Adjusted for the light theme");
    });

    it("keeps a bright button colour and switches to dark text instead", () => {
        const derived = deriveBrandingTokens("#ffd400", "#ffd400");
        const light = derived.light;

        expect(light?.actionAdjusted).toBe(false);
        expect(light?.tokens["--action"]).toBe("#ffd400");
        expect(light?.tokens["--on-action"]).not.toBe("#ffffff");

        expect(contrastRatio(light?.tokens["--action"] ?? "", light?.tokens["--on-action"] ?? ""))
            .toBeGreaterThanOrEqual(4.5);
    });

    it("maps every token to an inline style for previews", () => {
        const light = deriveBrandingTokens("#0055cc", "#66aaff").light;
        const style = tokenStyle(light?.tokens);

        expect(style["--azure" as keyof typeof style]).toBe("#0055cc");
        expect(style["--action-hover" as keyof typeof style]).toBe(light?.tokens["--action-hover"]);
        expect(tokenStyle(undefined)).toEqual({});
    });
});

describe("branding defaults", () => {
    it("resolves names, accents, and the optional support link", () => {
        const defaults = resolveBranding({revision: 1});

        expect(defaults.applicationName).toBe("Vontask Runtime");
        expect(defaults.shortName).toBe("Runtime");
        expect(defaults.accentLight).toBe(DEFAULT_ACCENT);
        expect(defaults.accentDark).toBe(DEFAULT_ACCENT);
        expect(defaults.support).toBeUndefined();

        const custom = resolveBranding({
            revision: 2, applicationName: "Acme Cloud", supportUrl: "https://support.example.com",
            supportLabel: "Contact support", signInMessage: "Use your work account.",
        });

        expect(custom.applicationName).toBe("Acme Cloud");
        expect(custom.shortName).toBe("Acme Cloud");
        expect(custom.support).toEqual({url: "https://support.example.com", label: "Contact support"});
        expect(custom.signInMessage).toBe("Use your work account.");
    });
});
