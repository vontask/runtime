import type {ReactElement, ReactNode} from "react";

import {Mark} from "@/app/mark";

interface FrameProps {
    readonly title: string;
    readonly summary?: ReactNode;
    readonly children: ReactNode;
}

/** The pages shown before a workspace is open. The rail widens into a panel that carries the mark. */
export function Frame({title, summary, children}: FrameProps): ReactElement {
    return (
        <div className="grid min-h-dvh grid-rows-[auto_1fr] bg-sheet md:grid-cols-[minmax(16rem,2fr)_3fr] md:grid-rows-1">
            <title>{`${title} · Vontask Runtime`}</title>
            <div className="relative flex items-center gap-3 overflow-hidden bg-rail px-4 py-4 text-rail-ink sm:px-8 md:items-start md:py-10">
                <Mark size={28} />
                <span className="text-lead font-semibold">Vontask Runtime</span>
                <svg
                    aria-hidden="true"
                    viewBox="0 0 440 420"
                    className="absolute -right-24 -bottom-16 hidden h-[74%] text-rail-lift md:block"
                    fill="currentColor"
                >
                    <path d="M160 20h260l-66 110H94z" className="fill-mark" />
                    <path d="M130 160h290l-66 110H64z" />
                    <path d="M100 300h320l-66 110H34z" />
                </svg>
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
