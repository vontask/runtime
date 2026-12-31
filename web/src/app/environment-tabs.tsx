import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {useWorkspace} from "./workspace";

interface TabProps {
    readonly label: string;
    readonly value: string | undefined;
    readonly selected: boolean;
}

function EnvironmentTab({label, value, selected}: TabProps): ReactElement {
    const colour: string = selected
        ? "z-10 border-rule bg-sheet font-semibold text-ink before:absolute before:inset-x-0 before:-top-px "
            + "before:h-[3px] before:bg-here after:absolute after:inset-x-0 after:-bottom-px after:h-px after:bg-sheet"
        : "border-transparent text-ink-soft hover:bg-hover hover:text-ink";

    return (
        <Link
            to="."
            search={previous => ({...previous, env: value})}
            replace
            // Otherwise "All environments" counts as the current page whichever environment is chosen.
            activeOptions={{explicitUndefined: true}}
            aria-current={selected ? "true" : undefined}
            className={`relative flex h-9 shrink-0 items-center border-x border-t px-3.5 whitespace-nowrap -outline-offset-2 pointer-coarse:h-11 ${colour}`}
        >
            {label}
        </Link>
    );
}

/**
 * The page is a sheet and its tab is the environment, so the environment is always visible and always attached to what
 * it changes. "All" is a real view, which compares environments instead of picking one.
 */
export function EnvironmentTabs(): ReactElement {
    const {environments, environment} = useWorkspace();

    return (
        <nav
            aria-label="Environment"
            className="-mb-px flex min-w-0 flex-1 self-end overflow-x-auto overflow-y-hidden px-4 pt-px [scrollbar-width:none] sm:px-7 md:-ml-px"
        >
            <EnvironmentTab label="All environments" value={undefined} selected={environment === undefined} />
            {environments.map(item => (
                <EnvironmentTab key={item.id} label={item.name} value={item.slug} selected={item === environment} />
            ))}
        </nav>
    );
}
