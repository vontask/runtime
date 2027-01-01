import type {CSSProperties, ReactElement} from "react";

import type {ColourScheme} from "@/features/branding/tokens";

import type {AppearanceTheme, ThemeTokenMap} from "./theme-state";

export function tokenStyle(tokens: ThemeTokenMap): CSSProperties {
    const style: Record<string, string> = {};

    for (const [name, value] of Object.entries(tokens)) {
        if (/^--[a-z0-9-]+$/i.test(name)) {
            style[name] = value;
        }
    }

    return style;
}

interface ThemeMockProps {
    readonly tokens: ThemeTokenMap;
    readonly mode: ColourScheme;
    readonly label?: string;
}

/** A small dashboard drawn only with a theme's tokens, so a gallery card shows what the theme actually changes. */
export function ThemeMock({tokens, mode, label}: ThemeMockProps): ReactElement {
    return (
        <div
            data-theme={mode}
            style={tokenStyle(tokens)}
            className="overflow-hidden rounded-xs bg-ground text-ink shadow-[inset_0_0_0_1px_var(--rule)]"
        >
            {label !== undefined && <span className="sr-only">{label}</span>}
            <div className="flex h-28">
                <div style={{background: "var(--rail)", color: "var(--rail-ink)"}} className="hidden w-7 shrink-0 flex-col items-center gap-1.5 py-2 sm:flex">
                    <span style={{background: "var(--azure)"}} className="size-2 rounded-xs" />
                    <span style={{background: "var(--rail-ink)"}} className="h-0.5 w-3 rounded-xs opacity-70" />
                    <span style={{background: "var(--rail-mute)"}} className="h-0.5 w-3 rounded-xs" />
                    <span style={{background: "var(--rail-mute)"}} className="h-0.5 w-3 rounded-xs" />
                </div>
                <div style={{background: "var(--sheet)"}} className="min-w-0 flex-1 p-2.5">
                    <div className="flex items-center justify-between gap-2">
                        <span style={{color: "var(--ink)"}} className="truncate text-tiny font-semibold">Overview</span>
                        <span style={{background: "var(--action)", color: "var(--on-action)"}} className="rounded-xs px-1.5 py-0.5 text-[10px] font-medium leading-3">
                            Deploy
                        </span>
                    </div>
                    <div style={{borderColor: "var(--rule)"}} className="mt-2 border-t pt-1.5">
                        <div className="flex items-center justify-between gap-2">
                            <span style={{color: "var(--ink-soft)"}} className="text-[10px] leading-3">northreach-production-1</span>
                            <span style={{color: "var(--here)"}} className="text-[10px] leading-3 font-medium">Running</span>
                        </div>
                    </div>
                    <div style={{borderColor: "var(--rule)"}} className="mt-1.5 border-t pt-1.5">
                        <div className="flex items-center gap-1.5">
                            <span style={{background: "var(--here-wash)"}} className="rounded-xs px-1.5 py-0.5 text-[10px] leading-3">
                                <span style={{color: "var(--here)"}}>Draft</span>
                            </span>
                            <span style={{color: "var(--ink-mute)"}} className="text-[10px] leading-3">2 changes</span>
                        </div>
                    </div>
                    <div className="mt-2 flex gap-1">
                        <span style={{background: "var(--sunk)", borderColor: "var(--rule)"}} className="h-3 flex-1 rounded-xs border" />
                        <span style={{background: "var(--sunk)", borderColor: "var(--rule)"}} className="h-3 flex-1 rounded-xs border" />
                        <span style={{background: "var(--raised)", borderColor: "var(--edge)"}} className="h-3 flex-1 rounded-xs border" />
                    </div>
                </div>
            </div>
        </div>
    );
}

interface ThemePreviewProps {
    readonly theme: AppearanceTheme;
    readonly previewUrl?: string | undefined;
}

/** A theme's visual preview: the packaged image when there is one, and both token-drawn modes. */
export function ThemePreview({theme, previewUrl}: ThemePreviewProps): ReactElement {
    return (
        <div className="grid gap-2">
            {previewUrl !== undefined && previewUrl !== "" && (
                <img
                    src={previewUrl}
                    alt="Packaged preview of this theme"
                    className="max-h-36 w-full rounded-xs object-cover shadow-[inset_0_0_0_1px_var(--rule)]"
                />
            )}
            <div className="grid grid-cols-2 gap-2">
                <ThemeMock tokens={theme.light} mode="light" label="Light preview drawn from the light tokens" />
                <ThemeMock tokens={theme.dark} mode="dark" label="Dark preview drawn from the dark tokens" />
            </div>
        </div>
    );
}
