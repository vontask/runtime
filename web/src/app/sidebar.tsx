import {createLink, Link} from "@tanstack/react-router";
import type {ComponentProps, ReactElement} from "react";

import {usePluginPageEntries} from "@/features/extensions/placement/plugin-slot";
import {pointIcon} from "@/features/extensions/placement/placement-text";
import {useUndecided, writeCount, type Undecided} from "@/features/loop/loop-use";
import {Icon} from "@/ui/icon";
import {Tooltip} from "@/ui/tooltip";

import {findPlace, listAreas, type Area} from "./areas";
import {useWorkspace} from "./workspace";
import {WorkspaceMenu} from "./workspace-menu";

interface AnchorProps extends ComponentProps<"a"> {
    readonly current: boolean;
}

function Anchor({current, ...rest}: AnchorProps): ReactElement {
    return <a {...rest} aria-current={current ? "page" : undefined} />;
}

/** The router would also mark every link whose address begins the current one, such as the overview on each page. */
const PlaceLink = createLink(Anchor);

const ENTRY = "relative flex h-8 items-center rounded-sm -outline-offset-2 transition-colors duration-100 "
    + "pointer-coarse:h-11";

const IDLE = "text-rail-mute hover:bg-rail-lift/60 hover:text-rail-ink";
const CURRENT = "bg-rail-lift font-medium text-rail-ink";

/** Counts what waits for a person, in words for anybody who does not see the number beside its name. */
function CountBadge({undecided}: {readonly undecided: Undecided}): ReactElement {
    const count: string = writeCount(undecided);

    return (
        <span className="ml-auto rounded-full bg-warn-wash px-1.5 text-tiny font-medium text-warn">
            <span aria-hidden>{count}</span>
            <span className="sr-only">
                {` ${count} ${undecided.count === 1 ? "change needs" : "changes need"} a decision`}
            </span>
        </span>
    );
}

interface AreaProps {
    readonly area: Area;
    readonly segment: string;
    readonly compact: boolean;
    readonly undecided: Undecided | undefined;
    readonly onOpen: (() => void) | undefined;
}

function AreaEntry({area, segment, compact, undecided, onOpen}: AreaProps): ReactElement | null {
    const {slug} = useWorkspace();
    const {label, icon, sections} = area;
    const [first] = sections;
    const place = findPlace(segment);
    const current: boolean = place?.area.label === label;
    const expanded: boolean = current && !compact && sections.length > 1;

    const badge: ReactElement | null = undecided !== undefined && undecided.count > 0
        ? <CountBadge undecided={undecided} />
        : null;

    if (first === undefined) {
        return null;
    }

    const entry: ReactElement = (
        <PlaceLink
            to={first.to}
            params={{workspace: slug}}
            search={previous => ({env: previous.env})}
            onClick={onOpen}
            aria-label={compact ? label : undefined}
            // The section marks the page when it is listed, and otherwise the area does.
            current={current && !expanded}
            className={`${ENTRY} ${compact ? "justify-center" : "gap-2.5 px-2"} ${current ? (expanded ? "font-medium text-rail-ink" : CURRENT) : IDLE}`}
        >
            {current && !expanded && <span aria-hidden="true" className="absolute inset-y-1.5 left-0 w-0.5 bg-azure" />}
            <Icon name={icon} />
            {!compact && <span className="truncate">{label}</span>}
            {!compact && !expanded && label === "Changes" && badge}
        </PlaceLink>
    );

    return (
        <li>
            {compact ? <Tooltip content={label} side="right">{entry}</Tooltip> : entry}
            {expanded && (
                <ul className="mb-1.5 ml-[15px] border-l border-rule pl-2">
                    {sections.map(section => {
                        const chosen: boolean = section.to === place?.section.to;

                        return (
                            <li key={section.to}>
                                <PlaceLink
                                    to={section.to}
                                    params={{workspace: slug}}
                                    search={previous => ({env: previous.env})}
                                    onClick={onOpen}
                                    current={chosen}
                                    className={`relative flex h-7 items-center rounded-sm px-2 -outline-offset-2 transition-colors duration-100 pointer-coarse:h-11 ${chosen ? `${CURRENT} before:absolute before:inset-y-0 before:-left-[9px] before:w-0.5 before:bg-azure` : IDLE}`}
                                >
                                    <span className="truncate">{section.label}</span>
                                    {section.to === "/$workspace/loop" && badge}
                                </PlaceLink>
                            </li>
                        );
                    })}
                </ul>
            )}
        </li>
    );
}

interface SidebarProps {
    /** The first segment of the address after the workspace. */
    readonly segment: string;
    /** Shows icons alone. */
    readonly compact?: boolean;
    readonly onOpen?: () => void;
}

/** The areas of the product. The current one lists its sections. */
export function Sidebar({segment, compact = false, onOpen}: SidebarProps): ReactElement {
    const workspace = useWorkspace();
    const undecided: Undecided | undefined = useUndecided();
    const pluginPages = usePluginPageEntries(workspace.tree.root?.scope.id);
    const areas: readonly Area[] = listAreas(workspace);
    const shared = {segment, compact, undecided, onOpen};

    return (
        <div className="flex min-h-0 flex-1 flex-col bg-rail text-rail-ink">
            <div className={`flex h-11 shrink-0 items-center ${compact ? "justify-center" : "px-2"}`}>
                <WorkspaceMenu compact={compact} />
            </div>
            <nav aria-label="Workspace" className="flex min-h-0 flex-1 flex-col overflow-y-auto px-2 pt-1.5 pb-2">
                <ul className="grid gap-0.5">
                    {areas.filter(({label}) => label !== "Settings").map(area => (
                        <AreaEntry key={area.label} area={area} {...shared} />
                    ))}
                </ul>
                {pluginPages.length > 0 && (
                    <>
                        <p className={compact ? "sr-only" : "px-2 pt-4 pb-1 text-note text-rail-mute"}>Plugins</p>
                        <ul className={`grid gap-0.5 ${compact ? "mt-2 border-t border-rule pt-2" : ""}`}>
                            {pluginPages.map(({placement: {activation, point}, label}) => (
                                <li key={`${activation.id}:${point.id}`}>
                                    <Link
                                        to="/$workspace/plugin-pages/$activationId/$pointId"
                                        params={{
                                            workspace: workspace.slug,
                                            activationId: activation.id,
                                            pointId: point.id,
                                        }}
                                        search={previous => ({env: previous.env})}
                                        onClick={onOpen}
                                        aria-label={`${label} (plugin ${activation.manifest.name})`}
                                        title={compact ? label : undefined}
                                        className={`${ENTRY} ${compact ? "justify-center" : "gap-2.5 px-2"} ${IDLE} data-[status=active]:bg-rail-lift data-[status=active]:font-medium data-[status=active]:text-rail-ink`}
                                    >
                                        <Icon name={pointIcon(point.icon)} />
                                        {!compact && <span className="truncate">{label}</span>}
                                    </Link>
                                </li>
                            ))}
                        </ul>
                    </>
                )}
                <ul className="mt-auto pt-2">
                    {areas.filter(({label}) => label === "Settings").map(area => (
                        <AreaEntry key={area.label} area={area} {...shared} />
                    ))}
                </ul>
            </nav>
        </div>
    );
}
