import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Mark} from "@/app/mark";
import {useColourScheme} from "@/app/theme";

import {useBranding} from "./branding";

interface BrandMarkProps {
    readonly size?: number;
    readonly className?: string;
}

/** The square mark, or the built-in mark when none is configured or the image fails to load. */
export function BrandMark({size = 26, className = ""}: BrandMarkProps): ReactElement {
    const {mark} = useBranding();
    const [failedURL, setFailedURL] = useState<string>();

    if (mark !== undefined && failedURL !== mark.url) {
        return (
            <img
                src={mark.url}
                alt=""
                width={size}
                height={size}
                onError={() => setFailedURL(mark.url)}
                style={{width: size, height: size}}
                className={`shrink-0 rounded-xs object-contain ${className}`}
            />
        );
    }

    return <Mark size={size} />;
}

interface BrandLogoProps {
    readonly size?: "rail" | "frame";
    readonly className?: string;
}

function logoFor(
    scheme: "light" | "dark",
    light: Schema<"BrandingImage"> | undefined,
    dark: Schema<"BrandingImage"> | undefined,
): Schema<"BrandingImage"> | undefined {
    return scheme === "dark" ? (dark ?? light) : (light ?? dark);
}

/**
 * The wordmark for the current colour scheme. A configured logo sits above the application name, and without one
 * the square mark takes its place.
 */
export function BrandLogo({size = "frame", className = ""}: BrandLogoProps): ReactElement {
    const branding = useBranding();
    const scheme = useColourScheme();
    const logo = logoFor(scheme, branding.logoLight, branding.logoDark);
    const [failedURL, setFailedURL] = useState<string>();

    if (size === "rail") {
        return (
            <span className={`flex flex-col items-center gap-1 ${className}`}>
                {logo !== undefined && failedURL !== logo.url ? (
                    <img
                        src={logo.url}
                        alt=""
                        onError={() => setFailedURL(logo.url)}
                        className="max-h-10 max-w-[64px] object-contain"
                    />
                ) : (
                    <BrandMark />
                )}
                <span className="max-w-full truncate text-[10px] leading-3 text-rail-mute">
                    {branding.shortName}
                </span>
            </span>
        );
    }

    return (
        <span className={`flex flex-col items-center gap-4 ${className}`}>
            {logo !== undefined && failedURL !== logo.url ? (
                <img
                    src={logo.url}
                    alt=""
                    onError={() => setFailedURL(logo.url)}
                    className="max-h-24 max-w-full object-contain md:max-h-32"
                />
            ) : (
                <>
                    <span className="md:hidden"><BrandMark size={28} /></span>
                    <span className="hidden md:block"><BrandMark size={144} /></span>
                </>
            )}
            <span className="text-center text-lead font-semibold md:text-name md:tracking-[-0.02em]">
                {branding.applicationName}
            </span>
        </span>
    );
}

/** The support link shown beside sign-in and setup, when the installation configured one. */
export function SupportLink(): ReactElement | null {
    const {support} = useBranding();

    if (support === undefined) {
        return null;
    }

    return (
        <p className="mt-6 text-note text-ink-mute">
            Need help?{" "}
            <a
                href={support.url}
                target="_blank"
                rel="noopener noreferrer"
                className="text-ink-soft underline decoration-edge underline-offset-2 hover:text-ink"
            >
                {support.label}
            </a>
        </p>
    );
}
