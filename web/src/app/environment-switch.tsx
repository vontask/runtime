import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {Icon} from "@/ui/icon";
import {Item, Menu} from "@/ui/menu";

import {useEnvironment, useWorkspace, type Environment} from "./workspace";

/** With more environments than this, a menu is quicker to read than a row. */
const ROW_LIMIT = 4;

interface OptionProps {
    readonly label: string;
    readonly value: string | undefined;
    readonly selected: boolean;
}

function EnvironmentOption({label, value, selected}: OptionProps): ReactElement {
    return (
        <Link
            to="."
            search={previous => ({...previous, env: value})}
            // Otherwise "All" counts as the current page whichever environment is chosen.
            activeOptions={{explicitUndefined: true}}
            aria-current={selected ? "true" : undefined}
            className={`flex h-6 items-center rounded-xs px-2 whitespace-nowrap transition-colors duration-100 ${selected ? "bg-hover font-medium text-ink inset-ring inset-ring-line" : "text-ink-soft hover:text-ink"}`}
        >
            {label}
        </Link>
    );
}

/** Chooses the environment that the page shows. "All environments" compares them instead of picking one. */
export function EnvironmentSwitch(): ReactElement | null {
    const {environments, environment} = useWorkspace();
    const selectEnvironment = useEnvironment();
    const rowed: boolean = environments.length <= ROW_LIMIT;

    if (environments.length === 0) {
        return null;
    }

    function drawItem(item: Environment | undefined): ReactElement {
        return (
            <Item key={item?.id ?? ""} checked={item === environment} onSelect={() => selectEnvironment(item)}>
                {item?.name ?? "All environments"}
            </Item>
        );
    }

    return (
        <>
            {rowed && (
                <nav
                    aria-label="Environment"
                    className="hidden shrink-0 items-center rounded-sm bg-sunk p-0.5 inset-ring inset-ring-rule lg:flex"
                >
                    <EnvironmentOption
                        label="All environments"
                        value={undefined}
                        selected={environment === undefined}
                    />
                    {environments.map(item => (
                        <EnvironmentOption
                            key={item.id}
                            label={item.name}
                            value={item.slug}
                            selected={item === environment}
                        />
                    ))}
                </nav>
            )}
            <span className={`min-w-0 ${rowed ? "lg:hidden" : ""}`}>
                <Menu
                    trigger={(
                        <button
                            type="button"
                            className="flex h-7 max-w-full min-w-0 items-center gap-1.5 rounded-sm px-2 inset-ring inset-ring-line hover:bg-hover pointer-coarse:h-9"
                        >
                            <span className="sr-only">Environment: </span>
                            <span className="truncate max-sm:max-w-24">
                                {environment?.name ?? <>All<span className="max-sm:sr-only"> environments</span></>}
                            </span>
                            <Icon name="down" size={12} className="text-ink-mute" />
                        </button>
                    )}
                >
                    {drawItem(undefined)}
                    {environments.map(drawItem)}
                </Menu>
            </span>
        </>
    );
}
