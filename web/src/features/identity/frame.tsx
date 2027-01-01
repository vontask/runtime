import type {ReactElement, ReactNode} from "react";

import {BrandLogo, SupportLink} from "@/features/branding/brand-image";
import {useBranding} from "@/features/branding/branding";
import {SafeModeBanner, SafeModeLink} from "@/features/extensions/safe-mode-banner";

interface FrameProps {
    readonly title: string;
    readonly summary?: ReactNode;
    readonly children: ReactNode;
}

/** The pages shown before a workspace is open. The rail widens into a panel that carries the whole mark. */
export function Frame({title, summary, children}: FrameProps): ReactElement {
    const {applicationName} = useBranding();

    return (
        <div className="flex min-h-dvh flex-col bg-ground">
            <SafeModeBanner />
            <div className="grid min-h-0 flex-1 grid-rows-[auto_1fr] bg-sheet md:grid-cols-[minmax(16rem,2fr)_3fr] md:grid-rows-1">
                <title>{`${title} · ${applicationName}`}</title>
                <div className="flex items-center gap-3 bg-rail px-4 py-4 text-rail-ink sm:px-8 md:flex-col md:justify-center md:gap-6">
                    <BrandLogo />
                </div>
                <main className="px-4 py-10 sm:px-8 md:self-center md:px-16">
                    <div className="w-full max-w-sm">
                        <h1 className="text-name font-semibold tracking-[-0.02em]">{title}</h1>
                        {summary !== undefined && <div className="mt-2 text-ink-soft">{summary}</div>}
                        <div className="mt-7">{children}</div>
                        <SupportLink />
                        <p className="mt-3 text-note text-ink-mute">
                            Theme making the page hard to read? <SafeModeLink />, or press Alt+Shift+S.
                        </p>
                    </div>
                </main>
            </div>
        </div>
    );
}
