import {Link, useNavigate} from "@tanstack/react-router";
import type {LinkProps} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import {Icon} from "./icon";
import {Heading, Item, Menu} from "./menu";

export interface SettingsEntry {
    readonly key: string;
    readonly label: string;
    /** A few words below the label, where it alone could be mistaken for another page. */
    readonly note?: string | undefined;
    readonly selected: boolean;
    readonly link: Pick<LinkProps, "to" | "params">;
}

export interface SettingsGroup {
    readonly label: string;
    readonly items: readonly SettingsEntry[];
}

interface LayoutProps {
    /** Names the navigation, such as "Workspace settings". */
    readonly label: string;
    readonly groups: readonly SettingsGroup[];
    readonly children: ReactNode;
}

function keepEnvironment(previous: {readonly env?: string}): {readonly env?: string} {
    return previous.env === undefined ? {} : {env: previous.env};
}

/**
 * The settings of a workspace, a group, or an instance. Pages are listed in groups beside the content, and behind one
 * button where the content is narrow. The width of the content decides, because panels can take space in a wide window.
 */
export function SettingsLayout({label, groups, children}: LayoutProps): ReactElement {
    const navigate = useNavigate();
    const shown: readonly SettingsGroup[] = groups.filter(group => group.items.length > 0);
    const current: SettingsEntry | undefined = shown.flatMap(group => group.items).find(item => item.selected);

    return (
        <div className="@container h-full">
            <div className="flex min-h-full flex-col @min-[44rem]:flex-row">
                <nav
                    aria-label={label}
                    className="sticky top-0 hidden max-h-[calc(100dvh-2.75rem)] w-52 shrink-0 self-start overflow-y-auto py-4 pr-2 pl-4 @min-[44rem]:block"
                >
                    {shown.map(group => (
                        <div key={group.label} className="mb-4">
                            <p className="px-2 pb-1 text-note text-ink-mute">{group.label}</p>
                            {group.items.map(item => (
                                <Link
                                    key={item.key}
                                    {...item.link}
                                    search={keepEnvironment}
                                    aria-current={item.selected ? "page" : undefined}
                                    className={`relative flex min-h-7 items-center rounded-sm px-2 py-1 -outline-offset-2 transition-colors duration-100 ${item.selected ? "bg-hover font-medium text-ink before:absolute before:inset-y-1.5 before:left-0 before:w-0.5 before:bg-azure" : "text-ink-soft hover:bg-hover hover:text-ink"}`}
                                >
                                    <span>
                                        {item.label}
                                        {item.note !== undefined && (
                                            <span className="block text-note font-normal text-ink-mute">{item.note}</span>
                                        )}
                                    </span>
                                </Link>
                            ))}
                        </div>
                    ))}
                </nav>
                <div className="border-b border-rule px-4 py-2 @min-[44rem]:hidden">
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
                        {shown.map(group => (
                            <div key={group.label}>
                                <Heading>{group.label}</Heading>
                                {group.items.map(item => (
                                    <Item
                                        key={item.key}
                                        checked={item.selected}
                                        note={item.note}
                                        onSelect={() => void navigate({...item.link, search: keepEnvironment})}
                                    >
                                        {item.label}
                                    </Item>
                                ))}
                            </div>
                        ))}
                    </Menu>
                </div>
                <div className="min-w-0 flex-1 @min-[44rem]:border-l @min-[44rem]:border-rule">{children}</div>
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

/** A group of related settings. Its rows are separated by lines. */
export function SettingsSection({title, note, actions, children}: SectionProps): ReactElement {
    return (
        <section className="mt-7 max-w-[56rem] first:mt-0">
            <div className="flex flex-wrap items-end justify-between gap-2 pb-2">
                <div>
                    <h2 className="text-lead font-semibold">{title}</h2>
                    {note !== undefined && <p className="max-w-[44rem] text-ink-mute">{note}</p>}
                </div>
                {actions !== undefined && <div className="flex gap-2">{actions}</div>}
            </div>
            <div className="divide-y divide-rule border-y border-rule">{children}</div>
        </section>
    );
}

interface RowProps {
    readonly label: ReactNode;
    readonly note?: ReactNode;
    /** The control, or the value with a button that changes it. */
    readonly children: ReactNode;
}

/** One setting: what it is on the left, and its control on the right or beneath it where space is short. */
export function SettingRow({label, note, children}: RowProps): ReactElement {
    return (
        <div className="flex flex-wrap items-center justify-between gap-x-8 gap-y-2 py-2.5">
            <div className="min-w-0 flex-1 basis-60">
                <div className="font-medium">{label}</div>
                {note !== undefined && <div className="max-w-[36rem] text-note text-ink-mute">{note}</div>}
            </div>
            <div className="flex max-w-full items-center gap-2">{children}</div>
        </div>
    );
}
