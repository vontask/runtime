import {Link, useSearch} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {Callout} from "@/ui/notice";

import {EXPERIMENTAL_TEXT} from "./extensions-text";
import {PackagesPanel} from "./packages-panel";
import {PublisherKeysPanel} from "./publisher-keys-panel";
import {ExtensionSettingsPanel} from "./extension-settings-panel";
import {ThemesPanel} from "./themes-panel";
import {ThemeEditor} from "./theme/theme-editor";

const TABS = [
    {key: "packages", label: "Packages"},
    {key: "themes", label: "Themes"},
    {key: "editor", label: "Theme editor"},
    {key: "keys", label: "Publisher keys"},
    {key: "settings", label: "Settings"},
] as const;

type TabKey = typeof TABS[number]["key"];

function tabFrom(value: string | undefined): TabKey {
    const found = TABS.find(tab => tab.key === value);

    return found?.key ?? "packages";
}

/** Installation-wide extension management: packages, themes, the theme editor, publisher keys, and trust switches. */
export function ExtensionsPanel(): ReactElement {
    const workspace = useWorkspace();
    const shown: string | undefined = useSearch({strict: false, select: search => search.show});
    const current: TabKey = tabFrom(shown);

    return (
        <div>
            <h2 className="text-lead font-semibold">Extensions</h2>
            <div className="mt-2 max-w-3xl">
                <Callout>
                    <p>
                        <strong className="font-semibold text-ink">Experimental.</strong>
                        {" "}
                        {EXPERIMENTAL_TEXT.replace("Extensions are experimental. ", "")}
                    </p>
                </Callout>
            </div>
            <nav aria-label="Extension management" className="mt-4 flex gap-6 overflow-x-auto border-b border-rule [scrollbar-width:none]">
                {TABS.map(tab => (
                    <Link
                        key={tab.key}
                        to="/$workspace/settings/$section"
                        params={{workspace: workspace.slug, section: "extensions"}}
                        search={previous => ({
                            ...(previous.env === undefined ? {} : {env: previous.env}),
                            show: tab.key,
                        })}
                        aria-current={tab.key === current ? "page" : undefined}
                        className={`relative -mb-px flex h-9 items-center whitespace-nowrap -outline-offset-2 pointer-coarse:h-11 ${
                            tab.key === current
                                ? "font-semibold after:absolute after:inset-x-0 after:bottom-0 after:h-[3px] "
                                    + "after:bg-here"
                                : "text-ink-soft hover:text-ink"
                        }`}
                    >
                        {tab.label}
                    </Link>
                ))}
            </nav>
            <div className="mt-6">
                {current === "packages" && <PackagesPanel />}
                {current === "themes" && <ThemesPanel />}
                {current === "editor" && <ThemeEditor />}
                {current === "keys" && <PublisherKeysPanel />}
                {current === "settings" && <ExtensionSettingsPanel />}
            </div>
        </div>
    );
}
