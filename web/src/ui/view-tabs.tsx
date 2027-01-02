import {Link} from "@tanstack/react-router";
import type {LinkProps} from "@tanstack/react-router";
import {useEffect, useRef} from "react";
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
    const navigation = useRef<HTMLElement>(null);
    const selectedKey: string = tabs.find(tab => tab.selected)?.key ?? "";

    useEffect(() => {
        const container: HTMLElement | null = navigation.current;

        const active: HTMLElement | null | undefined =
            container?.querySelector<HTMLElement>('[aria-current="page"]');

        if (container === null || active === undefined || active === null) {
            return;
        }

        const centred: number = active.offsetLeft - (container.clientWidth - active.offsetWidth) / 2;

        container.scrollLeft = Math.max(0, centred);
    }, [selectedKey]);

    return (
        <nav
            ref={navigation}
            aria-label={label}
            className="mt-3 flex gap-5 overflow-x-auto border-b border-rule [scrollbar-width:none]"
        >
            {tabs.map(({key, label: text, selected, link}) => (
                <Link
                    key={key}
                    {...link}
                    search={(previous: {readonly env?: string}) => ({env: previous.env})}
                    aria-current={selected ? "page" : undefined}
                    className={`relative -mb-px flex h-8 items-center whitespace-nowrap -outline-offset-2 pointer-coarse:h-11 ${selected ? "font-medium after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:bg-azure" : "text-ink-soft hover:text-ink"}`}
                >
                    {text}
                </Link>
            ))}
        </nav>
    );
}
