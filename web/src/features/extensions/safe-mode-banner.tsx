import {useEffect} from "react";
import type {ReactElement} from "react";

import {exitSafeMode, leaveSafeModeUrl, safeModeTarget, safeModeUrl} from "./safe-mode-links";
import {enterSafeMode, isSafeModeShortcut, modeStorage, readSafeMode} from "./safe-mode";

/** Alt+Shift+S enters safe mode from any page, before or after the dashboard paints. */
export function SafeModeHotkey(): null {
    useEffect(() => {
        function handle(event: KeyboardEvent): void {
            if (isSafeModeShortcut(event)) {
                event.preventDefault();
                enterSafeMode();
            }
        }

        addEventListener("keydown", handle);

        return () => removeEventListener("keydown", handle);
    }, []);

    return null;
}

/** The visible way into safe mode, for someone whose current theme has made the dashboard unusable. */
export function SafeModeLink({className = ""}: {readonly className?: string}): ReactElement {
    return (
        <a
            href={safeModeUrl(window.location.href)}
            onClick={() => {
                try {
                    modeStorage().setItem("runtime.safe-mode", "1");
                } catch {
                    // The parameter on the address takes effect on the next page load.
                }
            }}
            className={`underline decoration-edge underline-offset-2 hover:text-ink ${className}`}
        >
            Open safe mode
        </a>
    );
}

function extensionTarget(slug: string | undefined): string {
    if (slug !== undefined) {
        return `/${encodeURIComponent(slug)}/settings/extensions`;
    }

    return "/sign-in?next=%2F";
}

/** A persistent strip that explains safe mode and offers the extension screens and the way out. */
export function SafeModeBanner(): ReactElement | null {
    if (!readSafeMode(window.location.search, modeStorage())) {
        return null;
    }

    const slug: string | undefined = safeModeTarget();

    function leave(): void {
        exitSafeMode();
        window.location.assign(leaveSafeModeUrl(window.location.href));
    }

    return (
        <aside
            aria-label="Safe mode"
            data-safe-mode="true"
            className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-b border-rule bg-sunk px-4 py-1.5 text-note text-ink-soft sm:px-6 sm:py-2.5"
        >
            <span className="flex min-w-0 flex-1 items-center gap-2.5">
                <span aria-hidden="true" className="size-2 shrink-0 rounded-full bg-here" />
                <span className="min-w-0">
                    <strong className="font-semibold text-ink">Safe mode is on.</strong>
                    <span className="max-sm:hidden">
                        {" Themes and plugins are not loaded in this tab."}
                    </span>
                </span>
            </span>
            <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <a
                    href={extensionTarget(slug)}
                    className="font-medium text-here underline decoration-here/45 underline-offset-2 hover:decoration-here"
                >
                    {slug === undefined ? "Sign in for extension settings" : "Extension settings"}
                </a>
                <button
                    type="button"
                    onClick={leave}
                    className="font-medium text-ink underline decoration-edge underline-offset-2 hover:decoration-ink"
                >
                    Leave safe mode
                </button>
            </span>
        </aside>
    );
}
