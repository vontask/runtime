import type {ReactElement, ReactNode} from "react";

import {Mark} from "@/app/mark";

interface FrameProps {
    readonly title: string;
    readonly summary?: ReactNode;
    readonly children: ReactNode;
}

/** The pages shown before a workspace is open. The rail widens into a panel that carries the whole mark. */
export function Frame({title, summary, children}: FrameProps): ReactElement {
    return (
        <div className="grid min-h-dvh grid-rows-[auto_1fr] bg-sheet md:grid-cols-[minmax(16rem,2fr)_3fr] md:grid-rows-1">
            <title>{`${title} · Vontask Runtime`}</title>
            <div className="flex items-center gap-3 bg-rail px-4 py-4 text-rail-ink sm:px-8 md:flex-col md:justify-center md:gap-6">
                <span className="md:hidden"><Mark size={28} /></span>
                <span className="hidden md:block"><Mark size={144} /></span>
                <span className="text-lead font-semibold md:text-name md:tracking-[-0.02em]">Vontask Runtime</span>
            </div>
            <main className="px-4 py-10 sm:px-8 md:self-center md:px-16">
                <div className="w-full max-w-sm">
                    <h1 className="text-name font-semibold tracking-[-0.02em]">{title}</h1>
                    {summary !== undefined && <div className="mt-2 text-ink-soft">{summary}</div>}
                    <div className="mt-7">{children}</div>
                </div>
            </main>
        </div>
    );
}
