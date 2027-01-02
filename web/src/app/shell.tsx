import {Outlet, useMatches, useRouterState} from "@tanstack/react-router";
import {useEffect, useRef, useState} from "react";
import type {ReactElement} from "react";

import {useBranding} from "@/features/branding/branding";
import {DraftBar} from "@/features/drafts/draft-bar";
import {SafeModeBanner} from "@/features/extensions/safe-mode-banner";
import {PreviewBar} from "@/features/extensions/theme/preview-bar";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Shortcut} from "@/ui/menu";
import {Empty} from "@/ui/notice";
import {CrumbSlot} from "@/ui/page";
import {PanelToggle, ResizeHandle, SideDrawer, SplitPane, usePanel, type PanelState} from "@/ui/split-pane";
import {Glyph} from "@/ui/status";
import {Tooltip} from "@/ui/tooltip";

import {AccountMenu} from "./account-menu";
import {Breadcrumbs} from "./breadcrumbs";
import {CommandPalette} from "./command-palette";
import {EnvironmentSwitch} from "./environment-switch";
import {ScopeTree} from "./scope-tree";
import {SettingsFrame} from "./settings-frame";
import {Sidebar} from "./sidebar";
import {useWorkspace} from "./workspace";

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

interface KeyActions {
    readonly onSearch: () => void;
    readonly onSidebar: () => void;
}

/** Shortcuts need a modifier, because one character would fire for people who dictate or press keys by accident. */
function useShortcuts({onSearch, onSidebar}: KeyActions): void {
    useEffect(() => {
        function handle(event: KeyboardEvent): void {
            if (!(event.ctrlKey || event.metaKey) || event.shiftKey || event.altKey) {
                return;
            }

            const key: string = event.key.toLowerCase();

            if (key === "k") {
                event.preventDefault();

                onSearch();
            } else if (key === "b") {
                event.preventDefault();

                onSidebar();
            }
        }

        addEventListener("keydown", handle);

        return () => removeEventListener("keydown", handle);
    }, [onSearch, onSidebar]);
}

interface SearchProps {
    readonly onOpen: () => void;
}

function SearchButton({onOpen}: SearchProps): ReactElement {
    return (
        <>
            <button
                type="button"
                onClick={onOpen}
                className="hidden h-7 w-48 items-center gap-2 rounded-sm bg-sunk px-2 text-ink-mute inset-ring inset-ring-rule transition-colors duration-100 hover:text-ink hover:inset-ring-line xl:flex"
            >
                <Icon name="search" size={14} />
                Search
                <span className="ml-auto flex"><Shortcut keys="Ctrl K" /></span>
            </button>
            <Button small tone="quiet" icon="search" aria-label="Search" onClick={onOpen} className="xl:hidden" />
        </>
    );
}

/** How long a page may take to load what its address points at, in milliseconds. */
const ANCHOR_WAIT = 5_000;

/** What shows that a person has taken over, so the page must not move any more. */
const TAKEOVERS = ["wheel", "pointerdown", "keydown"] as const;

/** Keeps the section that an address names in view while the lists above it and the section itself still load. */
function followAnchor(sheet: HTMLElement, hash: string): () => void {
    const observer = new MutationObserver(align);
    const timer: number = window.setTimeout(stop, ANCHOR_WAIT);

    function align(): void {
        document.getElementById(hash)?.scrollIntoView();
    }

    function stop(): void {
        observer.disconnect();

        clearTimeout(timer);
        TAKEOVERS.forEach(name => removeEventListener(name, stop));
    }

    sheet.scrollTo({top: 0});
    observer.observe(sheet, {childList: true, subtree: true});

    TAKEOVERS.forEach(name => addEventListener(name, stop, {passive: true}));

    align();

    return stop;
}

export function Shell(): ReactElement {
    const {tree} = useWorkspace();
    const [palette, setPaletteOpen] = useState(false);
    const [slot, setCrumbSlot] = useState<HTMLElement | null>(null);
    const pathname: string = useRouterState({select: state => state.location.pathname});
    const hash: string = useRouterState({select: state => state.location.hash});
    const [, , segment = "", , view] = pathname.split("/");
    const layered: boolean = useMatches({select: matches => matches.some(match => match.staticData.environments)});
    const settings: boolean = useMatches({select: matches => matches.some(match => match.staticData.settings)});
    const applicable: boolean = useMatches({select: matches => matches.some(match => match.staticData.tree)});
    const sidebar: PanelState = usePanel("sidebar", {initial: 208, minimum: 176, maximum: 320});
    const applications: PanelState = usePanel("applications", {initial: 256, minimum: 192, maximum: 480});
    const sheet = useRef<HTMLElement>(null);

    // The configuration has a tree of files, and reaches the other applications through a switch above it.
    const nested: boolean = applicable && view !== "configuration";

    useShortcuts({onSearch: () => setPaletteOpen(true), onSidebar: sidebar.toggle});

    useEffect(() => {
        if (sheet.current === null) {
            return;
        }

        if (hash === "") {
            sheet.current.scrollTo({top: 0});

            return;
        }

        return followAnchor(sheet.current, hash);
    }, [pathname, hash]);

    const page: ReactElement = (
        <main
            ref={sheet}
            id="content"
            tabIndex={-1}
            className="relative min-h-0 flex-1 overflow-y-auto bg-sheet outline-none"
        >
            {tree.root === undefined && <Ungranted />}
            {tree.root !== undefined && (settings
                ? <SettingsFrame segment={segment}><Outlet /></SettingsFrame>
                : <Outlet />)}
        </main>
    );

    return (
        <CrumbSlot value={slot}>
            <div className="flex h-dvh flex-col bg-ground">
                <SafeModeBanner />
                <PreviewBar />
                <div className="flex min-h-0 flex-1">
                    <a
                        href="#content"
                        className="sr-only z-60 rounded-sm bg-raised px-3 py-2 shadow-float focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
                    >
                        Skip to content
                    </a>
                    <div
                        className="hidden shrink-0 flex-col overflow-hidden md:flex"
                        style={{width: sidebar.open ? `${sidebar.width}px` : "48px"}}
                    >
                        <Sidebar segment={segment} compact={!sidebar.open} />
                    </div>
                    <div className="hidden md:flex">
                        {sidebar.open
                            ? <ResizeHandle label="Resize sidebar" panel={sidebar} />
                            : <span className="w-px bg-rule" />}
                    </div>
                    <SideDrawer label="Navigation" open={sidebar.drawn} onChange={sidebar.setDrawn}>
                        <Sidebar segment={segment} onOpen={() => sidebar.setDrawn(false)} />
                    </SideDrawer>
                    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
                        <header
                            data-chrome
                            className="flex h-11 shrink-0 items-center gap-1.5 border-b border-rule pr-2 pl-1.5"
                        >
                            <PanelToggle label="sidebar" icon="menu" panel={sidebar} />
                            {nested && <PanelToggle label="applications" icon="tree" panel={applications} />}
                            <Breadcrumbs segment={segment} compact={!sidebar.open} slot={setCrumbSlot} />
                            <FeedStatus />
                            {layered === true && <EnvironmentSwitch />}
                            <SearchButton onOpen={() => setPaletteOpen(true)} />
                            <AccountMenu />
                        </header>
                        {nested
                            ? (
                                <SplitPane
                                    label="Applications"
                                    panel={applications}
                                    pane={<ScopeTree onOpen={() => applications.setDrawn(false)} />}
                                >
                                    {page}
                                </SplitPane>
                            )
                            : page}
                        <DraftBar />
                    </div>
                    <CommandPalette open={palette} onChange={setPaletteOpen} />
                </div>
            </div>
        </CrumbSlot>
    );
}

function Ungranted(): ReactElement {
    const {name} = useWorkspace();
    const {applicationName} = useBranding();

    return (
        <div className="px-4 pt-4 sm:px-6">
            <title>{`${name} · ${applicationName}`}</title>
            <h1 className="sr-only">{name}</h1>
            <Empty title={`You have no access in ${name} yet`}>
                You are a member of this workspace, but nobody has given you a role. Ask an administrator for access to
                the applications you work with.
            </Empty>
        </div>
    );
}
