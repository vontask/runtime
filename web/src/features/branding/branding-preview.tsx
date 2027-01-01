import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {useBranding} from "@/features/branding/branding";

import type {BrandingDraft} from "./branding-form";
import {BrandMark} from "./brand-image";
import {DEFAULT_ACCENT, deriveBrandingTokens, tokenStyle, type ColourScheme} from "./tokens";

interface BrandingPreviewProps {
    readonly draft: BrandingDraft;
}

interface PreviewLogoProps {
    readonly scheme: ColourScheme;
    readonly name: string;
}

/** The logo drawn for this background, or the square mark and name when that one is absent. */
function PreviewLogo({scheme, name}: PreviewLogoProps): ReactElement {
    const {logoLight, logoDark} = useBranding();
    const logo: Schema<"BrandingImage"> | undefined = scheme === "dark" ? logoDark : logoLight;
    const [failedURL, setFailedURL] = useState<string>();

    if (logo !== undefined && failedURL !== logo.url) {
        return (
            <span className="flex min-w-0 flex-col items-center gap-1.5">
                <img
                    src={logo.url}
                    alt=""
                    onError={() => setFailedURL(logo.url)}
                    className="max-h-9 max-w-full object-contain"
                />
                <span className="max-w-full text-center text-[9px] leading-tight font-semibold">{name}</span>
            </span>
        );
    }

    return (
        <span className="flex min-w-0 flex-col items-center gap-1.5">
            <BrandMark size={18} />
            <span className="max-w-full text-center text-[9px] leading-tight font-semibold">{name}</span>
        </span>
    );
}

interface ShellPreviewProps {
    readonly scheme: ColourScheme;
    readonly draft: BrandingDraft;
}

function ShellPreview({draft}: ShellPreviewProps): ReactElement {
    const branding = useBranding();
    const applicationName: string = draft.applicationName.trim() || branding.applicationName;
    const shortName: string = draft.shortName.trim() || draft.applicationName.trim() || branding.shortName;

    return (
        <div className="overflow-hidden rounded-sm bg-ground inset-ring inset-ring-rule">
            <div className="flex h-5 items-center gap-1.5 bg-sheet px-2">
                <span className="size-1.5 shrink-0 rounded-full bg-edge" />
                <span className="size-1.5 shrink-0 rounded-full bg-edge" />
                <span className="truncate text-[9px] leading-none text-ink-mute">
                    {`${applicationName} · Deployments`}
                </span>
            </div>
            <div className="flex min-h-32">
                <div className="flex w-12 shrink-0 flex-col items-center gap-1.5 bg-rail px-1 py-2 text-rail-ink">
                    <BrandMark size={18} />
                    <span className="max-w-full truncate text-[8px] leading-none text-rail-mute">{shortName}</span>
                    <span className="mt-1 h-1.5 w-7 rounded-xs bg-here" />
                    <span className="h-1.5 w-6 rounded-xs bg-rail-lift" />
                    <span className="h-1.5 w-7 rounded-xs bg-rail-lift" />
                    <span className="mt-auto h-1.5 w-6 rounded-xs bg-rail-lift" />
                </div>
                <div className="hidden w-16 shrink-0 flex-col gap-1.5 border-r border-rule bg-sheet p-2 sm:flex">
                    <span className="h-1.5 w-10 rounded-xs bg-ink-mute" />
                    <span className="h-1.5 w-12 rounded-xs bg-rule" />
                    <span className="ml-1 h-1.5 w-9 rounded-xs bg-rule" />
                    <span className="ml-1 h-1.5 w-10 rounded-xs bg-rule" />
                    <span className="h-1.5 w-8 rounded-xs bg-rule" />
                </div>
                <div className="min-w-0 flex-1 bg-sheet p-2.5">
                    <div className="flex items-center justify-between gap-2">
                        <span className="truncate text-tiny leading-none font-semibold">Deployments</span>
                        <span className="shrink-0 rounded-sm bg-action px-1.5 py-0.5 text-[9px] leading-none font-medium whitespace-nowrap text-on-action">
                            Deploy
                        </span>
                    </div>
                    <div className="mt-2 grid gap-1.5">
                        <div className="flex items-center gap-1.5 rounded-xs bg-sunk px-1.5 py-1">
                            <span className="size-1.5 shrink-0 rounded-full bg-gain" />
                            <span className="h-1.5 min-w-0 flex-1 rounded-xs bg-rule" />
                            <span className="shrink-0 text-[9px] leading-none whitespace-nowrap text-ink-mute">
                                Running
                            </span>
                        </div>
                        <div className="flex items-center gap-1.5 rounded-xs bg-here-wash px-1.5 py-1">
                            <span className="size-1.5 shrink-0 rounded-full bg-action" />
                            <span className="h-1.5 min-w-0 flex-1 rounded-xs bg-edge" />
                            <span className="shrink-0 text-[9px] leading-none font-medium whitespace-nowrap text-here">
                                Deploying
                            </span>
                        </div>
                    </div>
                    <div className="mt-2.5 flex items-center gap-2">
                        <span className="shrink-0 text-[9px] leading-none font-medium whitespace-nowrap text-here underline">
                            View activity
                        </span>
                        <span className="h-1.5 min-w-0 flex-1 rounded-xs bg-rule" />
                    </div>
                </div>
            </div>
        </div>
    );
}

interface SignInPreviewProps {
    readonly scheme: ColourScheme;
    readonly draft: BrandingDraft;
}

function SignInPreview({scheme, draft}: SignInPreviewProps): ReactElement {
    const branding = useBranding();
    const applicationName: string = draft.applicationName.trim() || branding.applicationName;
    const message: string = draft.signInMessage.trim();
    const supportURL: string = draft.supportUrl.trim();
    const supportLabel: string = draft.supportLabel.trim() || "Support";

    return (
        <div className="overflow-hidden rounded-sm bg-sheet inset-ring inset-ring-rule">
            <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)]">
                <div className="flex min-w-0 flex-col items-center justify-center gap-2 bg-rail p-2 text-rail-ink">
                    <PreviewLogo scheme={scheme} name={applicationName} />
                </div>
                <div className="min-w-0 p-2.5">
                    <span className="block text-tiny leading-none font-semibold">Sign in</span>
                    {message !== "" && (
                        <p className="mt-1 line-clamp-2 rounded-xs bg-sunk px-1.5 py-1 text-[9px] leading-tight text-ink-soft">
                            {message}
                        </p>
                    )}
                    <div className="mt-2 grid gap-1.5">
                        <span className="h-5 rounded-xs bg-raised inset-ring inset-ring-edge/60" />
                        <span className="h-5 rounded-xs bg-raised inset-ring inset-ring-edge/60" />
                        <span className="grid h-5 place-items-center rounded-xs bg-action text-[9px] leading-none font-medium text-on-action">
                            Sign in
                        </span>
                    </div>
                    <p className="mt-2 text-[9px] leading-tight text-ink-mute">
                        {supportURL === "" ? (
                            "Reset your account"
                        ) : (
                            <>
                                Need help?{" "}
                                <span className="break-words text-here underline">{supportLabel}</span>
                            </>
                        )}
                    </p>
                </div>
            </div>
        </div>
    );
}

const SCHEMES: readonly {readonly scheme: ColourScheme; readonly label: string}[] = [
    {scheme: "light", label: "Light theme"},
    {scheme: "dark", label: "Dark theme"},
];

/** Both themes, refreshed as the form changes and before anything is saved. */
export function BrandingPreview({draft}: BrandingPreviewProps): ReactElement {
    const derived = deriveBrandingTokens(
        draft.lightIsCustom ? draft.accentLight.trim() : DEFAULT_ACCENT,
        draft.darkIsCustom ? draft.accentDark.trim() : DEFAULT_ACCENT,
    );

    return (
        <div className="grid gap-4">
            {SCHEMES.map(({scheme, label}) => (
                <figure key={scheme} className="min-w-0">
                    <figcaption className="mb-2 flex items-center gap-2 text-note leading-none font-medium text-ink-soft">
                        <span
                            className="size-3 shrink-0 rounded-full bg-action inset-ring inset-ring-edge/40"
                            style={tokenStyle(derived[scheme]?.tokens)}
                        />
                        {label}
                    </figcaption>
                    <div
                        data-theme={scheme}
                        role="img"
                        aria-label={`Preview of the application shell and the sign-in page in the ${scheme} theme`}
                        style={tokenStyle(derived[scheme]?.tokens)}
                        className="grid gap-3 rounded-md bg-ground p-3 text-ink inset-ring inset-ring-rule"
                    >
                        <div aria-hidden="true" className="grid gap-3">
                            <ShellPreview scheme={scheme} draft={draft} />
                            <SignInPreview scheme={scheme} draft={draft} />
                        </div>
                    </div>
                </figure>
            ))}
        </div>
    );
}
