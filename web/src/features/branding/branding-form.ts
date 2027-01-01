import type {Schema} from "@/api/client";

import {DEFAULT_ACCENT} from "./tokens";

export interface BrandingDraft {
    readonly applicationName: string;
    readonly shortName: string;
    readonly accentLight: string;
    readonly accentDark: string;
    readonly lightIsCustom: boolean;
    readonly darkIsCustom: boolean;
    readonly supportUrl: string;
    readonly supportLabel: string;
    readonly signInMessage: string;
}

export function draftBranding(raw: Schema<"Branding">): BrandingDraft {
    return {
        applicationName: raw.applicationName ?? "",
        shortName: raw.shortName ?? "",
        accentLight: raw.accentLight ?? DEFAULT_ACCENT,
        accentDark: raw.accentDark ?? DEFAULT_ACCENT,
        lightIsCustom: raw.accentLight !== undefined,
        darkIsCustom: raw.accentDark !== undefined,
        supportUrl: raw.supportUrl ?? "",
        supportLabel: raw.supportLabel ?? "",
        signInMessage: raw.signInMessage ?? "",
    };
}

function blankToNull(value: string): string | null {
    const trimmed: string = value.trim();

    return trimmed === "" ? null : trimmed;
}

function accentValue(value: string, custom: boolean): string | null {
    return custom ? value.trim().toLowerCase() : null;
}

export function buildBrandingPut(draft: BrandingDraft, revision: number): Schema<"BrandingPut"> {
    const support: string | null = blankToNull(draft.supportUrl);

    return {
        revision,
        applicationName: blankToNull(draft.applicationName),
        shortName: blankToNull(draft.shortName),
        accentLight: accentValue(draft.accentLight, draft.lightIsCustom),
        accentDark: accentValue(draft.accentDark, draft.darkIsCustom),
        supportUrl: support,
        supportLabel: support === null ? null : blankToNull(draft.supportLabel),
        signInMessage: blankToNull(draft.signInMessage),
    };
}

export function brandingDraftChanged(draft: BrandingDraft, raw: Schema<"Branding">): boolean {
    const initial: BrandingDraft = draftBranding(raw);
    const candidate: Schema<"BrandingPut"> = buildBrandingPut(draft, raw.revision);
    const saved: Schema<"BrandingPut"> = buildBrandingPut(initial, raw.revision);

    return JSON.stringify(candidate) !== JSON.stringify(saved);
}

export function draftProblems(draft: BrandingDraft): Readonly<Record<string, string>> {
    const problems: Record<string, string> = {};
    const colour = /^#[0-9a-f]{6}$/i;

    if (draft.lightIsCustom && !colour.test(draft.accentLight.trim())) {
        problems["accentLight"] = "Use a six-digit hexadecimal colour.";
    }

    if (draft.darkIsCustom && !colour.test(draft.accentDark.trim())) {
        problems["accentDark"] = "Use a six-digit hexadecimal colour.";
    }

    if (draft.supportUrl.trim() !== "") {
        let parsed: URL | undefined;

        try {
            parsed = new URL(draft.supportUrl.trim());
        } catch {
            parsed = undefined;
        }

        if (parsed === undefined || (parsed.protocol !== "http:" && parsed.protocol !== "https:")) {
            problems["supportUrl"] = "Use an HTTP or HTTPS address.";
        }
    }

    if (draft.applicationName.trim().length > 80) {
        problems["applicationName"] = "Use at most 80 characters.";
    }

    if (draft.shortName.trim().length > 40) {
        problems["shortName"] = "Use at most 40 characters.";
    }

    if (draft.supportLabel.trim().length > 80) {
        problems["supportLabel"] = "Use at most 80 characters.";
    }

    if (draft.signInMessage.trim().length > 500) {
        problems["signInMessage"] = "Use at most 500 characters.";
    }

    return problems;
}
