import type {ReactElement, ReactNode} from "react";

import {BrandLogo, SupportLink} from "@/features/branding/brand-image";
import {useBranding} from "@/features/branding/branding";
import {SafeModeBanner, SafeModeLink} from "@/features/extensions/safe-mode-banner";

interface FrameProps {
    readonly title: string;
    readonly summary?: ReactNode;
    readonly children: ReactNode;
}

/** The pages shown before a workspace is open: the installation's identity on one side, and one task on the other. */
export function Frame({title, summary, children}: FrameProps): ReactElement {
    const {applicationName} = useBranding();

    return (
        <div className="flex min-h-dvh flex-col bg-ground">
            <SafeModeBanner />
            <div className="grid min-h-0 flex-1 grid-rows-[auto_1fr] bg-sheet md:grid-cols-[minmax(18rem,5fr)_7fr] md:grid-rows-1">
                <title>{`${title} · ${applicationName}`}</title>
                <div className="flex items-center border-b border-rule bg-rail px-4 py-3 text-rail-ink sm:px-8 md:flex-col md:justify-center md:border-r md:border-b-0 md:py-10">
                    <BrandLogo className="max-md:flex-row max-md:gap-3 max-md:[&_img]:max-h-8" />
                </div>
                <div className="flex min-w-0 flex-col px-4 sm:px-8 md:px-16">
                    <main className="mx-auto w-full max-w-sm py-10 md:my-auto">
                        <h1 className="text-display font-semibold tracking-[-0.02em]">{title}</h1>
                        {summary !== undefined && <div className="mt-2 text-ink-soft">{summary}</div>}
                        <div className="mt-7">{children}</div>
                    </main>
                    <footer className="mx-auto mt-auto w-full max-w-sm border-t border-rule py-4 text-note text-ink-mute [&>p:first-child]:mt-0">
                        <SupportLink />
                        <p className="mt-1">
                            Theme making the page hard to read? <SafeModeLink />, or press Alt+Shift+S.
                        </p>
                    </footer>
                </div>
            </div>
        </div>
    );
}
