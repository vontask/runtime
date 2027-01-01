import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Mark} from "@/app/mark";
import {useBranding} from "@/features/branding/branding";

import type {BrandingDraft} from "./branding-form";
import {DEFAULT_ACCENT, deriveBrandingTokens, tokenStyle, type ColourScheme} from "./tokens";

interface BrandingPreviewProps {
    readonly draft: BrandingDraft;
}

function PreviewMark({size = 18}: {readonly size?: number}): ReactElement {
    const {mark} = useBranding();

    if (mark === undefined) {
        return <Mark size={size} />;
    }

    return <img src={mark.url} alt="" width={size} height={size} className="shrink-0 rounded-xs object-contain" />;
}

function PreviewLogo({scheme, name}: {readonly scheme: ColourScheme; readonly name: string}): ReactElement {
    const {logoLight, logoDark} = useBranding();

    const logo: Schema<"BrandingImage"> | undefined = scheme === "dark"
        ? (logoDark ?? logoLight)
        : (logoLight ?? logoDark);

    if (logo !== undefined) {
        return <img src={logo.url} alt="" className="max-h-11 max-w-[7rem] object-contain" />;
    }

    return (
        <span className="flex items-center gap-2">
            <PreviewMark size={20} />
            <span className="truncate text-note font-semibold">{name}</span>
        </span>
    );
}

function ShellPreview({scheme, draft}: {readonly scheme: ColourScheme; readonly draft: BrandingDraft}): ReactElement {
    const branding = useBranding();
    const applicationName: string = draft.applicationName.trim() || branding.applicationName;

    return (
        <div className="overflow-hidden rounded-sm bg-ground inset-ring inset-ring-rule">
            <div className="flex h-5 items-center gap-1.5 bg-sheet px-2">
                <span className="size-1.5 rounded-full bg-edge" />
                <span className="size-1.5 rounded-full bg-edge" />
                <span className="truncate text-[9px] text-ink-mute">{`${applicationName} · Deployments`}</span>
            </div>
            <div className="flex min-h-40">
                <div className="flex w-14 shrink-0 flex-col items-center gap-1.5 bg-rail px-1 py-2 text-rail-ink">
                    <PreviewLogo scheme={scheme} name={applicationName} />
                    <span className="mt-1 h-1.5 w-8 rounded-xs bg-here" />
                    <span className="h-1.5 w-7 rounded-xs bg-rail-lift" />
                    <span className="h-1.5 w-8 rounded-xs bg-rail-lift" />
                    <span className="mt-auto h-1.5 w-7 rounded-xs bg-rail-lift" />
                </div>
                <div className="hidden w-20 shrink-0 flex-col gap-1.5 border-r border-rule bg-sheet p-2 sm:flex">
                    <span className="h-1.5 w-12 rounded-xs bg-ink-mute" />
                    <span className="h-1.5 w-14 rounded-xs bg-rule" />
                    <span className="ml-1 h-1.5 w-11 rounded-xs bg-rule" />
                    <span className="ml-1 h-1.5 w-12 rounded-xs bg-rule" />
                    <span className="h-1.5 w-10 rounded-xs bg-rule" />
                </div>
                <div className="min-w-0 flex-1 bg-sheet p-2.5">
                    <div className="flex items-center justify-between gap-2">
                        <span className="text-tiny font-semibold">Deployments</span>
                        <span className="rounded-sm bg-action px-1.5 py-0.5 text-[9px] font-medium text-on-action">
                            Deploy
                        </span>
                    </div>
                    <div className="mt-2 grid gap-1.5">
                        <div className="flex items-center gap-1.5 rounded-xs bg-sunk px-1.5 py-1">
                            <span className="size-1.5 rounded-full bg-gain" />
                            <span className="h-1.5 flex-1 rounded-xs bg-rule" />
                            <span className="text-[9px] text-ink-mute">Running</span>
                        </div>
                        <div className="flex items-center gap-1.5 rounded-xs bg-here-wash px-1.5 py-1">
                            <span className="size-1.5 rounded-full bg-action" />
                            <span className="h-1.5 flex-1 rounded-xs bg-edge" />
                            <span className="text-[9px] font-medium text-here">Deploying</span>
                        </div>
                    </div>
                    <div className="mt-2.5 flex items-center gap-2">
                        <span className="text-[9px] font-medium text-here underline">View activity</span>
                        <span className="h-1.5 w-10 rounded-xs bg-rule" />
                    </div>
                </div>
            </div>
        </div>
    );
}

function SignInPreview({scheme, draft}: {readonly scheme: ColourScheme; readonly draft: BrandingDraft}): ReactElement {
    const branding = useBranding();
    const applicationName: string = draft.applicationName.trim() || branding.applicationName;
    const message: string = draft.signInMessage.trim();
    const supportURL: string = draft.supportUrl.trim();
    const supportLabel: string = draft.supportLabel.trim() || "Support";

    return (
        <div className="overflow-hidden rounded-sm bg-sheet inset-ring inset-ring-rule">
            <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1.4fr)]">
                <div className="flex flex-col items-center justify-center gap-2 bg-rail p-2 text-rail-ink">
                    <PreviewLogo scheme={scheme} name={applicationName} />
                </div>
                <div className="min-w-0 p-2.5">
                    <span className="text-tiny font-semibold">Sign in</span>
                    {message !== "" && (
                        <p className="mt-1 line-clamp-2 rounded-xs bg-sunk px-1.5 py-1 text-[9px] text-ink-soft">
                            {message}
                        </p>
                    )}
                    <div className="mt-2 grid gap-1.5">
                        <span className="h-5 rounded-xs bg-raised inset-ring inset-ring-edge/60" />
                        <span className="h-5 rounded-xs bg-raised inset-ring inset-ring-edge/60" />
                        <span className="grid h-5 place-items-center rounded-xs bg-action text-[9px] font-medium text-on-action">
                            Sign in
                        </span>
                    </div>
                    <p className="mt-2 text-[9px] text-ink-mute">
                        {supportURL === "" ? (
                            "Reset your account"
                        ) : (
                            <>
                                Need help? <span className="text-here underline">{supportLabel}</span>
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
        <div className="grid gap-4 lg:grid-cols-2">
            {SCHEMES.map(({scheme, label}) => (
                <figure key={scheme} className="min-w-0">
                    <figcaption className="mb-2 flex items-center gap-2 text-note font-medium text-ink-soft">
                        <span
                            className="size-3 rounded-full bg-action inset-ring inset-ring-edge/40"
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
