import {Link} from "@tanstack/react-router";
import type {LinkProps} from "@tanstack/react-router";
import type {ReactElement} from "react";

interface ViewTab {
    readonly key: string;
    readonly label: string;
    readonly selected: boolean;
    readonly link: Pick<LinkProps, "to" | "params">;
}

interface TabsProps {
    readonly label: string;
    readonly tabs: readonly ViewTab[];
}

/** Moves between the pages of one subject. These are links, so each page has an address. */
export function ViewTabs({label, tabs}: TabsProps): ReactElement {
    return (
        <nav aria-label={label} className="mt-4 flex gap-6 overflow-x-auto border-b border-rule [scrollbar-width:none]">
            {tabs.map(({key, label: text, selected, link}) => (
                <Link
                    key={key}
                    {...link}
                    search={(previous: {readonly env?: string}) => ({env: previous.env})}
                    aria-current={selected ? "page" : undefined}
                    className={`relative -mb-px flex h-9 items-center whitespace-nowrap -outline-offset-2 pointer-coarse:h-11 ${selected ? "font-semibold after:absolute after:inset-x-0 after:bottom-0 after:h-[3px] after:bg-here" : "text-ink-soft hover:text-ink"}`}
                >
                    {text}
                </Link>
            ))}
        </nav>
    );
}
