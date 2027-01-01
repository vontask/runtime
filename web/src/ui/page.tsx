import type {ReactElement, ReactNode} from "react";

import {useBranding} from "@/features/branding/branding";

interface PageProps {
    readonly title: string;
    /** Sits above the title, usually the ancestors of what is being viewed. */
    readonly trail?: ReactNode;
    readonly summary?: ReactNode;
    readonly actions?: ReactNode;
    readonly tabs?: ReactNode;
    /** Fits the page into the window, for content that scrolls by itself. */
    readonly fill?: boolean;
    readonly children: ReactNode;
}

export function Page({title, trail, summary, actions, tabs, fill = false, children}: PageProps): ReactElement {
    const {applicationName} = useBranding();

    return (
        <div className={`px-4 pt-5 sm:px-8 sm:pt-7 ${fill ? "flex h-full min-h-120 flex-col pb-4" : "pb-24"}`}>
            <title>{`${title} · ${applicationName}`}</title>
            <header>
                {trail !== undefined && <div className="mb-1 text-ink-mute">{trail}</div>}
                <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
                    <div className="min-w-0">
                        <h1 className="text-name font-semibold tracking-[-0.02em] break-words">{title}</h1>
                        {summary !== undefined && <div className="mt-1.5 max-w-3xl text-ink-soft">{summary}</div>}
                    </div>
                    {actions !== undefined && <div className="flex flex-wrap gap-2 pt-1">{actions}</div>}
                </div>
                {tabs}
            </header>
            <div className={`${tabs === undefined ? "mt-6" : "mt-5"} ${fill ? "flex min-h-0 flex-1 flex-col" : ""}`}>
                {children}
            </div>
        </div>
    );
}

interface SectionProps {
    readonly title: string;
    readonly note?: ReactNode;
    readonly actions?: ReactNode;
    readonly children: ReactNode;
}

export function Section({title, note, actions, children}: SectionProps): ReactElement {
    return (
        <section className="mt-9 first:mt-0">
            <div className="mb-1.5 flex flex-wrap items-end justify-between gap-3">
                <div>
                    <h2 className="text-lead font-semibold">{title}</h2>
                    {note !== undefined && <p className="max-w-2xl text-ink-mute">{note}</p>}
                </div>
                {actions !== undefined && <div className="flex gap-2">{actions}</div>}
            </div>
            {children}
        </section>
    );
}
