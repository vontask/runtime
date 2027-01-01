import {Link, Outlet, useMatches, useRouterState} from "@tanstack/react-router";
import {Dialog as Primitive} from "radix-ui";
import {useEffect, useRef, useState} from "react";
import type {ReactElement} from "react";

import {BrandLogo, BrandMark} from "@/features/branding/brand-image";
import {useBranding} from "@/features/branding/branding";
import {DraftBar} from "@/features/drafts/draft-bar";
import {usePluginPageEntries} from "@/features/extensions/placement/plugin-slot";
import {pointIcon} from "@/features/extensions/placement/placement-text";
import {SafeModeBanner} from "@/features/extensions/safe-mode-banner";
import {PreviewBar} from "@/features/extensions/theme/preview-bar";
import {useUndecided, writeCount, type Undecided} from "@/features/loop/loop-use";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Empty} from "@/ui/notice";
import {Glyph} from "@/ui/status";
import {Tooltip} from "@/ui/tooltip";

import {AccountMenu} from "./account-menu";
import {AREAS} from "./areas";
import {CommandPalette} from "./command-palette";
import {EnvironmentTabs} from "./environment-tabs";
import {ScopeTree} from "./scope-tree";
import {useWorkspace} from "./workspace";
import {WorkspaceMenu} from "./workspace-menu";

interface NavigationProps {
    readonly wide?: boolean;
    readonly onOpen?: () => void;
}

function Navigation({wide = false, onOpen}: NavigationProps): ReactElement {
    const {slug, holds, tree} = useWorkspace();
    const undecided: Undecided | undefined = useUndecided();
    const pluginPages = usePluginPageEntries(tree.root?.scope.id);
    const page: string = useRouterState({select: ({location}) => location.pathname.split("/")[2] ?? ""});

    const shape: string = wide
        ? "flex h-11 items-center gap-3 px-4"
        : "relative flex h-[52px] min-h-11 flex-col items-center justify-center gap-1 text-tiny";

    // In a short window the entries move closer together before they scroll. The page itself never grows.
    return (
        <nav aria-label="Workspace" className={wide ? "grid grid-cols-2" : "flex min-h-0 flex-1 flex-col overflow-y-auto [scrollbar-width:thin]"}>
            {AREAS.filter(area => (area.needs === undefined || holds(area.needs))
                && (area.needsAny === undefined || area.needsAny.some(permission => holds(permission)))).map(area => (
                <Link
                    key={area.to}
                    to={area.to}
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    activeOptions={{exact: area.to === "/$workspace", includeSearch: false}}
                    onClick={onOpen}
                    className={`${shape} ${area.pages?.includes(page) === true ? "bg-rail-lift text-rail-ink" : "text-rail-mute"} -outline-offset-2 outline-rail-ink hover:text-rail-ink data-[status=active]:bg-rail-lift data-[status=active]:text-rail-ink ${area.label === "Settings" && !wide ? "mt-auto" : ""}`}
                >
                    <Icon name={area.icon} size={wide ? 16 : 18} />
                    {area.label}
                    {area.label === "Loop" && undecided !== undefined && undecided.count > 0 && (
                        <CountBadge undecided={undecided} wide={wide} />
                    )}
                </Link>
            ))}
            {pluginPages.map(({placement, label}) => (
                <Link
                    key={`${placement.activation.id}:${placement.point.id}`}
                    to="/$workspace/extensions/pages/$activationId/$pointId"
                    params={{
                        workspace: slug,
                        activationId: placement.activation.id,
                        pointId: placement.point.id,
                    }}
                    search={previous => ({env: previous.env})}
                    onClick={onOpen}
                    aria-label={`${label} (plugin ${placement.activation.manifest.name})`}
                    className={`${shape} text-rail-mute -outline-offset-2 outline-rail-ink hover:text-rail-ink data-[status=active]:bg-rail-lift data-[status=active]:text-rail-ink`}
                >
                    <Icon name={pointIcon(placement.point.icon)} size={wide ? 16 : 18} />
                    <span className="max-w-full truncate">{label}</span>
                </Link>
            ))}
        </nav>
    );
}

interface BadgeProps {
    readonly undecided: Undecided;
    readonly wide: boolean;
}

/** Counts what waits for a person, in words for anybody who does not see the number beside its icon. */
function CountBadge({undecided, wide}: BadgeProps): ReactElement {
    const count: string = writeCount(undecided);

    return (
        <span
            className={`rounded-full bg-rail-ink px-1.5 text-tiny leading-4 font-semibold text-rail tabular-nums ${wide ? "ml-auto" : "absolute top-1 left-1/2 ml-1"}`}
        >
            <span aria-hidden>{count}</span>
            <span className="sr-only">
                {` ${count} ${undecided.count === 1 ? "change waits" : "changes wait"} for a decision`}
            </span>
        </span>
    );
}

function Drawer(): ReactElement {
    const [open, setDrawerOpen] = useState(false);
    const {applicationName} = useBranding();

    function close(): void {
        setDrawerOpen(false);
    }

    return (
        <Primitive.Root open={open} onOpenChange={setDrawerOpen}>
            <Primitive.Trigger asChild>
                <Button tone="quiet" icon="menu" aria-label="Open navigation" className="md:hidden" />
            </Primitive.Trigger>
            <Primitive.Portal>
                <Primitive.Overlay className="fixed inset-0 z-40 bg-veil" />
                <Primitive.Content
                    aria-describedby={undefined}
                    className="fixed inset-y-0 left-0 z-50 flex w-[min(20rem,88vw)] flex-col bg-ground shadow-float data-[state=open]:animate-slide"
                >
                    <Primitive.Title className="sr-only">Navigation</Primitive.Title>
                    <div className="flex items-center gap-3 bg-rail px-4 py-3 text-rail-ink">
                        <BrandMark />
                        <span className="min-w-0 truncate font-semibold">{applicationName}</span>
                    </div>
                    <div className="bg-rail py-2 text-rail-ink"><Navigation wide onOpen={close} /></div>
                    <div className="flex items-center justify-between py-2.5 pr-2.5"><WorkspaceMenu /></div>
                    <ScopeTree onOpen={close} />
                </Primitive.Content>
            </Primitive.Portal>
        </Primitive.Root>
    );
}

function FeedStatus(): ReactElement {
    const {feed} = useWorkspace();

    // The region is always present, because one that arrives with its text is often not announced.
    return (
        <span role="status" className="contents">
            {feed === "lost" && (
                <Tooltip content="Live updates stopped. This page refreshes every 15 seconds until they return.">
                    <span tabIndex={0} className="flex items-center gap-1.5 px-2 text-note text-warn">
                        <Glyph tone="unknown" />
                        <span className="max-sm:sr-only">Reconnecting</span>
                    </span>
                </Tooltip>
            )}
        </span>
    );
}

export function Shell(): ReactElement {
    const {tree} = useWorkspace();
    const [palette, setPaletteOpen] = useState(false);
    const layered: boolean = useMatches({select: matches => matches.some(match => match.staticData.environments)});
    const pathname: string = useRouterState({select: state => state.location.pathname});
    const sheet = useRef<HTMLElement>(null);

    useEffect(() => {
        sheet.current?.scrollTo({top: 0});
    }, [pathname]);

    useEffect(() => {
        function handle(event: KeyboardEvent): void {
            // A shortcut of one character would fire for people who dictate or who press keys by accident.
            if (event.key.toLowerCase() === "k" && (event.ctrlKey || event.metaKey)) {
                event.preventDefault();

                setPaletteOpen(true);
            }
        }

        addEventListener("keydown", handle);

        return () => removeEventListener("keydown", handle);
    }, []);

    return (
        <div className="flex h-dvh flex-col bg-ground">
            <SafeModeBanner />
            <PreviewBar />
            <div className="grid min-h-0 flex-1 grid-cols-1 md:grid-cols-[76px_minmax(13rem,17rem)_minmax(0,1fr)]">
                <a
                    href="#content"
                    className="sr-only z-60 rounded-sm bg-raised px-3 py-2 shadow-float focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
                >
                    Skip to content
                </a>
                <div className="hidden min-h-0 flex-col bg-rail pb-2 text-rail-ink md:flex">
                    <span className="grid min-h-14 shrink-0 place-items-center px-1 py-2">
                        <BrandLogo size="rail" />
                    </span>
                    <Navigation />
                </div>
                <aside aria-label="Applications" className="hidden min-h-0 flex-col md:flex">
                    <div className="flex h-14 items-center"><WorkspaceMenu /></div>
                    <ScopeTree />
                </aside>
                <div className="flex min-h-0 min-w-0 flex-col">
                    <div className="flex shrink-0 flex-wrap items-end justify-between gap-x-4 md:h-14 md:flex-nowrap">
                        <div className="flex w-full items-center py-2 pl-2 md:hidden">
                            <Drawer />
                            <span className="min-w-0 flex-1"><WorkspaceMenu /></span>
                            <Button
                                tone="quiet"
                                icon="search"
                                aria-label="Search"
                                onClick={() => setPaletteOpen(true)}
                            />
                            <FeedStatus />
                            <AccountMenu />
                        </div>
                        {layered ? <EnvironmentTabs /> : <span />}
                        <div className="hidden h-full shrink-0 items-center gap-1 pr-4 md:flex">
                            <FeedStatus />
                            <Button tone="quiet" icon="search" onClick={() => setPaletteOpen(true)}>
                                Search
                                <kbd className="ml-1 font-mono text-tiny text-ink-mute">Ctrl K</kbd>
                            </Button>
                            <AccountMenu />
                        </div>
                    </div>
                    <main
                        ref={sheet}
                        id="content"
                        tabIndex={-1}
                        className="relative min-h-0 flex-1 overflow-y-auto border-t border-rule bg-sheet outline-none md:border-l"
                    >
                        {tree.root === undefined ? <Ungranted /> : <Outlet />}
                    </main>
                    <DraftBar />
                </div>
                <CommandPalette open={palette} onChange={setPaletteOpen} />
            </div>
        </div>
    );
}

function Ungranted(): ReactElement {
    const {name} = useWorkspace();
    const {applicationName} = useBranding();

    return (
        <div className="px-4 pt-7 sm:px-8">
            <title>{`${name} · ${applicationName}`}</title>
            <Empty title={`You have no access in ${name} yet`}>
                You are a member of this workspace, but nobody has granted you a role. Ask an administrator for a grant
                on the applications you work with.
            </Empty>
        </div>
    );
}
