import {Link, useNavigate, useParams} from "@tanstack/react-router";
import type {ReactElement, Ref} from "react";

import {Icon} from "@/ui/icon";
import {Item, Menu} from "@/ui/menu";

import {findPlace, listAreas, type Place, type Section} from "./areas";
import {findTopic} from "./settings-map";
import {useWorkspace, type Workspace} from "./workspace";

interface CrumbProps {
    readonly to: Section["to"];
    readonly label: string;
}

function SectionCrumb({to, label}: CrumbProps): ReactElement {
    const {slug} = useWorkspace();

    return (
        <Link
            to={to}
            params={{workspace: slug}}
            search={previous => ({env: previous.env})}
            activeOptions={{exact: true, includeSearch: false}}
            className="truncate rounded-xs text-ink-soft hover:text-ink"
        >
            {label}
        </Link>
    );
}

function Slash(): ReactElement {
    return <span aria-hidden="true" className="text-edge">/</span>;
}

interface TrailProps {
    readonly segment: string;
    /** The sidebar does not show the sections, so the breadcrumbs offer them. */
    readonly compact: boolean;
    /** Where a detail page adds its own name. */
    readonly slot: Ref<HTMLSpanElement>;
}

/** Says where the page belongs. The last part comes from the page itself when it shows a single thing. */
export function Breadcrumbs({segment, compact, slot}: TrailProps): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {section: topic} = useParams({strict: false});
    const navigate = useNavigate();
    const place: Place | undefined = findPlace(segment);

    const siblings: readonly Section[] = listAreas(workspace)
        .find(({label}) => label === place?.area.label)?.sections ?? [];

    const grouped: boolean = (place?.area.sections.length ?? 0) > 1;
    const setting: string | undefined = findTopic(segment, topic)?.label;
    const [first] = siblings;

    return (
        <nav aria-label="Breadcrumbs" className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden px-1 py-1">
            {place !== undefined && (
                <>
                    <span className={`flex min-w-0 items-center ${grouped ? "max-sm:hidden" : ""}`}>
                        <SectionCrumb to={first?.to ?? place.section.to} label={place.area.label} />
                    </span>
                    {grouped && (
                        <>
                            <span className="contents max-sm:hidden"><Slash /></span>
                            {/* A narrow window has room for the name of the page alone, and a way back to its list. */}
                            <Link
                                to={place.section.to}
                                params={{workspace: workspace.slug}}
                                search={previous => ({env: previous.env})}
                                aria-label={`Back to ${place.section.label}`}
                                className={"hidden size-8 shrink-0 place-items-center rounded-sm text-ink-soft hover:bg-hover "
                                    + "hover:text-ink max-sm:in-[nav:has([data-page-crumb])]:grid"}
                            >
                                <Icon name="left" />
                            </Link>
                            <span className="flex min-w-0 max-sm:in-[nav:has([data-page-crumb])]:hidden">
                                <SectionCrumb to={place.section.to} label={place.section.label} />
                            </span>
                            {siblings.length > 1 && (
                                <span className={`max-sm:in-[nav:has([data-page-crumb])]:hidden ${compact ? "" : "md:hidden"}`}>
                                    <Menu
                                        align="start"
                                        trigger={(
                                            <button
                                                type="button"
                                                aria-label={`Other pages in ${place.area.label}`}
                                                className="grid size-6 place-items-center rounded-xs text-ink-mute hover:bg-hover hover:text-ink"
                                            >
                                                <Icon name="down" size={12} />
                                            </button>
                                        )}
                                    >
                                        {siblings.map(item => (
                                            <Item
                                                key={item.to}
                                                checked={item.to === place.section.to}
                                                onSelect={() => void navigate({
                                                    to: item.to,
                                                    params: {workspace: workspace.slug},
                                                    search: previous => ({env: previous.env}),
                                                })}
                                            >
                                                {item.label}
                                            </Item>
                                        ))}
                                    </Menu>
                                </span>
                            )}
                        </>
                    )}
                    {setting !== undefined && (
                        <>
                            <Slash />
                            <span className="truncate text-ink-soft">{setting}</span>
                        </>
                    )}
                </>
            )}
            <span ref={slot} className="contents" />
        </nav>
    );
}
