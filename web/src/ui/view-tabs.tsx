import {Link, useNavigate} from "@tanstack/react-router";
import type {LinkProps} from "@tanstack/react-router";
import {useEffect, useRef, useState} from "react";
import type {ReactElement} from "react";

import {Icon} from "./icon";
import {Item, Menu} from "./menu";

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

function keepEnvironment(previous: {readonly env?: string}): {readonly env?: string} {
    return previous.env === undefined ? {} : {env: previous.env};
}

/**
 * Moves between the pages of one subject. These are links, so each page has an address. Where they do not all fit, one
 * button names the current page and opens a menu with every page, so none is cut off.
 */
export function ViewTabs({label, tabs}: TabsProps): ReactElement {
    // Other labels need another width, so they are measured from the start.
    return <FittingTabs key={tabs.map(tab => tab.label).join("/")} label={label} tabs={tabs} />;
}

function FittingTabs({label, tabs}: TabsProps): ReactElement {
    const navigate = useNavigate();
    const navigation = useRef<HTMLElement>(null);
    const requiredWidth = useRef(0);
    const [folded, setTabsFolded] = useState(false);
    const current: ViewTab | undefined = tabs.find(tab => tab.selected);

    useEffect(() => {
        const container: HTMLElement | null = navigation.current;

        if (container === null || typeof ResizeObserver !== "function") {
            return undefined;
        }

        // It also reports the first size, before the page is drawn.
        const observer = new ResizeObserver(() => {
            if (folded) {
                setTabsFolded(container.clientWidth < requiredWidth.current);

                return;
            }

            if (container.scrollWidth > container.clientWidth) {
                requiredWidth.current = container.scrollWidth;

                setTabsFolded(true);
            }
        });

        observer.observe(container);

        return () => observer.disconnect();
    }, [folded, current?.key]);

    return (
        <nav
            ref={navigation}
            aria-label={label}
            className={`mt-3 border-b border-rule ${folded ? "pb-2" : "flex gap-5 overflow-x-auto [scrollbar-width:none]"}`}
        >
            {folded
                ? (
                    <Menu
                        align="start"
                        trigger={(
                            <button
                                type="button"
                                className="flex h-8 max-w-full items-center gap-2 rounded-sm px-2.5 font-medium inset-ring inset-ring-line hover:bg-hover pointer-coarse:h-10"
                            >
                                <span className="truncate">{current?.label ?? label}</span>
                                <Icon name="down" className="text-ink-mute" />
                                <span className="sr-only">{`. ${label}`}</span>
                            </button>
                        )}
                    >
                        {tabs.map(({key, label: text, selected, link}) => (
                            <Item
                                key={key}
                                checked={selected}
                                onSelect={() => void navigate({...link, search: keepEnvironment})}
                            >
                                {text}
                            </Item>
                        ))}
                    </Menu>
                )
                : tabs.map(({key, label: text, selected, link}) => (
                    <Link
                        key={key}
                        {...link}
                        search={keepEnvironment}
                        aria-current={selected ? "page" : undefined}
                        className={`relative -mb-px flex h-8 items-center whitespace-nowrap -outline-offset-2 pointer-coarse:h-11 ${selected ? "font-medium after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:bg-azure" : "text-ink-soft hover:text-ink"}`}
                    >
                        {text}
                    </Link>
                ))}
        </nav>
    );
}
