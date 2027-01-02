import {useNavigate, useSearch} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Choice} from "@/ui/field";

import {EXPERIMENTAL_TEXT} from "./extensions-text";
import {ExtensionSettingsPanel} from "./extension-settings-panel";
import {PackagesPanel} from "./packages-panel";
import {PublisherKeysPanel} from "./publisher-keys-panel";
import {ThemesPanel} from "./themes-panel";
import {ThemeEditor} from "./theme/theme-editor";

const VIEWS = [
    {value: "packages", label: "Packages"},
    {value: "themes", label: "Themes"},
    {value: "settings", label: "Trust and availability"},
] as const;

type View = typeof VIEWS[number]["value"];

function viewFrom(show: string | undefined): View {
    switch (show) {
        case "themes":
        case "editor":
            return "themes";
        case "settings":
        case "keys":
            return "settings";
        default:
            return "packages";
    }
}

/** Installation-wide packages, themes, and trust. Earlier addresses of single parts still open them. */
export function ExtensionsPanel(): ReactElement {
    const workspace = useWorkspace();
    const navigate = useNavigate();
    const shown: string | undefined = useSearch({strict: false, select: search => search.show});
    const current: View = viewFrom(shown);

    function open(show: string): void {
        void navigate({
            to: "/$workspace/settings/$section",
            params: {workspace: workspace.slug, section: "extensions"},
            search: previous => ({...(previous.env === undefined ? {} : {env: previous.env}), show}),
        });
    }

    return (
        <div>
            <h2 className="text-lead font-semibold">Plugins and themes</h2>
            <p className="mb-3 max-w-2xl text-ink-mute">{EXPERIMENTAL_TEXT}</p>
            <div className="mb-4 flex flex-wrap items-center gap-2">
                <Choice label="Show" value={current} options={VIEWS} onChange={open} />
                {shown === "editor" && (
                    <Button small tone="quiet" onClick={() => open("themes")}>Back to themes</Button>
                )}
            </div>
            {current === "packages" && <PackagesPanel />}
            {current === "themes" && (shown === "editor" ? <ThemeEditor /> : <ThemesPanel />)}
            {current === "settings" && (
                <>
                    <ExtensionSettingsPanel />
                    <div className="mt-7">
                        <PublisherKeysPanel />
                    </div>
                </>
            )}
        </div>
    );
}
