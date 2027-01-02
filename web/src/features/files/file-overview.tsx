import {Link} from "@tanstack/react-router";
import {useEffect, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {usePreference} from "@/app/preference";
import {Button} from "@/ui/button";
import {Icon, type IconName} from "@/ui/icon";

const RECENT_LIMIT = 8;
const ROW_LIMIT = 8;

/**
 * Remembers the files that were opened last, the latest first. Everything that shows the same application shares them,
 * as it shares the open folders. Only paths are kept, never what a file holds.
 */
export function useRecent(name: string, open: string | undefined): readonly string[] {
    const [stored, storeRecent] = usePreference(`files.recent.${name}`);
    const recent: readonly string[] = stored === undefined || stored === "" ? [] : stored.split("\n");

    useEffect(() => {
        if (open !== undefined && recent[0] !== open) {
            storeRecent([open, ...recent.filter(path => path !== open)].slice(0, RECENT_LIMIT).join("\n"));
        }
        // Only opening a file counts, not a change of the list in another window.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [name, open]);

    return recent;
}

export interface OverviewEntry {
    readonly key: string;
    readonly icon: IconName;
    readonly label: string;
    readonly detail?: ReactNode;
    /** The part of the address that opens the entry. */
    readonly search: Readonly<Record<string, string | undefined>>;
}

export interface OverviewGroup {
    readonly title: string;
    readonly note?: string;
    readonly entries: readonly OverviewEntry[];
}

interface OverviewProps {
    readonly summary: ReactNode;
    /** Groups without entries are left out. */
    readonly groups: readonly OverviewGroup[];
}

/** What deserves attention among the files, beside a tree that already lists them all. */
export function FileOverview({summary, groups}: OverviewProps): ReactElement {
    return (
        <div className="max-w-3xl pt-2">
            <p className="text-ink-soft">{summary}</p>
            {groups.filter(({entries}) => entries.length > 0).map(group => (
                <OverviewSection key={group.title} group={group} />
            ))}
        </div>
    );
}

function OverviewSection({group}: {readonly group: OverviewGroup}): ReactElement {
    const {title, note, entries} = group;
    const [whole, setWholeShown] = useState(false);
    const shown: readonly OverviewEntry[] = whole ? entries : entries.slice(0, ROW_LIMIT);
    const rest: number = entries.length - shown.length;

    return (
        <section aria-label={title} className="mt-6">
            <h3 className="font-semibold">
                {title} <span className="ml-1 font-normal text-ink-mute tabular-nums">{entries.length}</span>
            </h3>
            {note !== undefined && <p className="text-note text-ink-mute">{note}</p>}
            <ul className="mt-1.5 border-t border-rule">
                {shown.map(({key, icon, label, detail, search}) => (
                    <li key={key} className="border-b border-rule">
                        <Link
                            to="."
                            search={previous => ({...previous, ...search})}
                            className="flex min-h-8 items-center gap-2 py-1 -outline-offset-2 hover:bg-hover pointer-coarse:min-h-11"
                        >
                            <Icon name={icon} className="shrink-0 text-ink-mute" />
                            <span className="min-w-0 flex-1 break-all">{label}</span>
                            {detail !== undefined && (
                                <span className="max-w-1/2 text-right text-note text-ink-mute">{detail}</span>
                            )}
                        </Link>
                    </li>
                ))}
            </ul>
            {rest > 0 && (
                <Button small tone="quiet" className="mt-1" onClick={() => setWholeShown(true)}>
                    Show {rest} more
                </Button>
            )}
        </section>
    );
}
