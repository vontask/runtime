import {queryOptions, useQuery} from "@tanstack/react-query";
import {createContext, use, useEffect, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useColourScheme} from "@/app/theme";

import {applyBrandingTokens, DEFAULT_ACCENT} from "./tokens";

export const DEFAULT_APPLICATION_NAME = "Vontask Runtime";

export const DEFAULT_SHORT_NAME = "Runtime";

export interface BrandingValue {
    readonly raw: Schema<"Branding">;
    readonly applicationName: string;
    readonly shortName: string;
    readonly accentLight: string;
    readonly accentDark: string;
    readonly support: {readonly url: string; readonly label: string} | undefined;
    readonly signInMessage: string | undefined;
    readonly logoLight: Schema<"BrandingImage"> | undefined;
    readonly logoDark: Schema<"BrandingImage"> | undefined;
    readonly mark: Schema<"BrandingImage"> | undefined;
    readonly favicon: Schema<"BrandingImage"> | undefined;
}

declare global {
    interface Window {
        __RUNTIME_BRANDING__?: unknown;
    }
}

/** Resolves the product defaults around the values that the installation configured. */
export function resolveBranding(raw: Schema<"Branding">): BrandingValue {
    const applicationName: string = raw.applicationName ?? DEFAULT_APPLICATION_NAME;
    const shortName: string = raw.shortName ?? raw.applicationName ?? DEFAULT_SHORT_NAME;

    return {
        raw,
        applicationName,
        shortName,
        accentLight: raw.accentLight ?? DEFAULT_ACCENT,
        accentDark: raw.accentDark ?? DEFAULT_ACCENT,
        support: raw.supportUrl === undefined
            ? undefined
            : {url: raw.supportUrl, label: raw.supportLabel ?? "Support"},
        signInMessage: raw.signInMessage,
        logoLight: raw.logoLight,
        logoDark: raw.logoDark,
        mark: raw.mark,
        favicon: raw.favicon,
    };
}

export const brandingQuery = queryOptions({
    queryKey: ["branding"],
    queryFn: ({signal}) => unwrap(api.GET("/branding", {signal})),
    staleTime: 30_000,
    retry: false,
});

function isBranding(value: unknown): value is Schema<"Branding"> {
    return typeof value === "object" && value !== null && "revision" in value
        && typeof value.revision === "number";
}

function readPreloaded(): Schema<"Branding"> | undefined {
    const value: unknown = window.__RUNTIME_BRANDING__;

    return isBranding(value) ? value : undefined;
}

const DEFAULT_BRANDING: BrandingValue = resolveBranding({revision: 0});

const BrandingContext = createContext<BrandingValue>(DEFAULT_BRANDING);

function applyFavicon(favicon: Schema<"BrandingImage"> | undefined): void {
    let link: HTMLLinkElement | null = document.querySelector('link[rel="icon"]');

    if (link === null) {
        link = document.createElement("link");
        link.rel = "icon";
        document.head.appendChild(link);
    }

    link.href = favicon?.url ?? "/mark.svg";
    link.type = favicon?.contentType ?? "image/svg+xml";
}

/**
 * Supplies the installation's identity to every screen. Rendering waits for the first answer so that the product
 * default never flashes before the configured identity, and falls back to the defaults when branding cannot load.
 */
export function BrandingProvider({children}: {readonly children: ReactNode}): ReactElement | null {
    const result = useQuery({...brandingQuery, initialData: readPreloaded()});
    const scheme = useColourScheme();
    const [waited, setWaited] = useState(false);
    const value: BrandingValue = resolveBranding(result.data ?? {revision: 0});
    const accentLight: string | undefined = result.data?.accentLight;
    const accentDark: string | undefined = result.data?.accentDark;

    useEffect(() => {
        const timer = setTimeout(() => setWaited(true), 700);

        return () => clearTimeout(timer);
    }, []);

    useEffect(() => {
        applyBrandingTokens(accentLight, accentDark, scheme);

        return () => applyBrandingTokens(undefined, undefined, scheme);
    }, [accentLight, accentDark, scheme]);

    useEffect(() => {
        applyFavicon(value.favicon);
    }, [value.favicon]);

    if (result.data === undefined && result.isPending && !waited) {
        return null;
    }

    return <BrandingContext value={value}>{children}</BrandingContext>;
}

export function useBranding(): BrandingValue {
    return use(BrandingContext);
}
