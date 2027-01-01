import {useMutation, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Empty, Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {extensionStateQuery, extensionThemesQuery, useExtensionRefresh} from "./extension-queries";
import {ThemePreview} from "./theme/theme-preview";
import {useThemePreview} from "./theme/theme-provider";
import type {AppearanceTheme} from "./theme/theme-state";

export function themeAppearance(theme: Schema<"ExtensionTheme">): AppearanceTheme {
    return {
        versionId: theme.versionId,
        packageId: theme.packageId,
        version: theme.version,
        name: theme.name,
        digest: theme.digest,
        light: theme.light,
        dark: theme.dark,
        ...(theme.css === undefined ? {} : {css: theme.css}),
        ...(theme.cssUrl === undefined ? {} : {cssUrl: theme.cssUrl}),
    };
}

/** The installed theme gallery, with browser-local previews, installation activation, and export. */
export function ThemesPanel(): ReactElement {
    const themes = useQuery(extensionThemesQuery);
    const state = useQuery(extensionStateQuery);
    const {startPreview, endPreview, preview, safeMode} = useThemePreview();
    const refresh = useExtensionRefresh();
    const announce = useToast();
    const workspace = useWorkspace();
    const [exporting, setExporting] = useState<string | undefined>();
    const [actionError, setActionError] = useState<unknown>(undefined);

    const activate = useMutation({
        mutationFn: (versionId: string) => {
            if (state.data === undefined) {
                return Promise.reject(new Error("The extension settings have not loaded yet."));
            }

            return unwrap(api.POST("/extensions/themes/{versionId}/activate", {
                params: {path: {versionId}},
                body: {revision: state.data.revision},
            }));
        },
        onSuccess: async theme => {
            setActionError(undefined);

            if (preview?.theme.versionId === theme.versionId) {
                endPreview();
            }

            await refresh();
            announce(`Activated ${theme.name} ${theme.version} for the installation`);
        },
        onError: error => setActionError(error),
    });

    const deactivate = useMutation({
        mutationFn: () => {
            if (state.data === undefined) {
                return Promise.reject(new Error("The extension settings have not loaded yet."));
            }

            return unwrap(api.DELETE("/extensions/themes/active", {params: {query: {revision: state.data.revision}}}));
        },
        onSuccess: async () => {
            setActionError(undefined);
            await refresh();
            announce("Deactivated the active theme. Product defaults apply again.");
        },
        onError: error => setActionError(error),
    });

    async function exportTheme(theme: Schema<"ExtensionTheme">): Promise<void> {
        setExporting(theme.versionId);
        setActionError(undefined);

        try {
            const path: string = `/api/v1/extensions/themes/${encodeURIComponent(theme.versionId)}/export`;
            const response: Response = await fetch(path, {credentials: "same-origin"});

            if (!response.ok) {
                throw new Error(response.status === 404
                    ? "The theme version is no longer installed."
                    : `The export failed with status ${response.status}.`);
            }

            const disposition: string = response.headers.get("Content-Disposition") ?? "";
            const found: RegExpExecArray | null = /filename="([^"]+)"/.exec(disposition);
            const filename: string = found?.[1] ?? `${theme.packageId.replace("/", "-")}-${theme.version}.vrpkg`;
            const blob: Blob = await response.blob();
            const address: string = URL.createObjectURL(blob);
            const anchor: HTMLAnchorElement = document.createElement("a");

            anchor.href = address;
            anchor.download = filename;
            document.body.append(anchor);
            anchor.click();
            anchor.remove();
            URL.revokeObjectURL(address);
            announce(`Exported ${filename}`);
        } catch (error) {
            setActionError(error);
        } finally {
            setExporting(undefined);
        }
    }

    if (themes.data === undefined && themes.error !== null) {
        return <Failure error={themes.error} subject="the installed themes" retry={themes.refetch} />;
    }

    if (themes.data === undefined) {
        return <Pending rows={4} label="Loading themes" />;
    }

    const items: readonly Schema<"ExtensionTheme">[] = themes.data;

    return (
        <div>
            <Section
                title="Themes"
                note={"One theme is active for the whole installation. Trying a theme applies it only in this "
                    + "browser for at most thirty minutes, and you can keep or end it at any time. Branding colours "
                    + "still take priority over a theme accent."}
                actions={(
                    <Link
                        to="/$workspace/settings/$section"
                        params={{workspace: workspace.slug, section: "extensions"}}
                        search={previous => ({
                            ...(previous.env === undefined ? {} : {env: previous.env}),
                            show: "editor",
                        })}
                        className="inline-flex h-8 items-center rounded-sm px-3 text-note font-medium text-ink-soft hover:bg-hover hover:text-ink"
                    >
                        Open theme editor
                    </Link>
                )}
            >
                <Refusal error={actionError} />
                {items.length === 0 ? (
                    <Empty
                        title="No themes are installed"
                        action={(
                            <Link
                                to="/$workspace/settings/$section"
                                params={{workspace: workspace.slug, section: "extensions"}}
                                search={previous => ({
                                    ...(previous.env === undefined ? {} : {env: previous.env}),
                                    show: "packages",
                                })}
                                className="inline-flex h-8 items-center rounded-sm bg-action px-3 font-medium text-on-action hover:bg-action-hover"
                            >
                                Go to packages
                            </Link>
                        )}
                    >
                        Install a theme package, or open the theme editor to create a custom theme with your own light
                        and dark colours and CSS. Without a theme, Runtime uses its product colours.
                    </Empty>
                ) : (
                    <ul className="mt-5 grid gap-6 sm:grid-cols-2 xl:grid-cols-3">
                        {items.map(theme => {
                            const active: boolean = theme.active
                                || state.data?.activeThemeVersionId === theme.versionId;

                            const trying: boolean = preview?.theme.versionId === theme.versionId;

                            const facts: string = `By ${theme.publisher} · `
                                + `${String(Object.keys(theme.light).length)} light and `
                                + `${String(Object.keys(theme.dark).length)} dark tokens`
                                + (theme.assetCount > 0 ? ` · ${String(theme.assetCount)} assets` : "");

                            return (
                                <li
                                    key={theme.versionId}
                                    aria-label={`${theme.name} ${theme.version}`}
                                    className="flex min-w-0 flex-col rounded-md bg-raised p-3.5 inset-ring inset-ring-rule"
                                >
                                    <div className="flex items-start justify-between gap-2">
                                        <div className="min-w-0">
                                            <h3 className="font-semibold break-words">{theme.name}</h3>
                                            <p className="font-mono text-note text-ink-mute break-all">{`${theme.packageId} ${theme.version}`}</p>
                                        </div>
                                        <div className="flex shrink-0 flex-wrap justify-end gap-1">
                                            {active && (
                                                <span className="rounded-xs bg-here-wash px-1.5 py-0.5 text-tiny font-medium text-here">Active</span>
                                            )}
                                            {trying && (
                                                <span className="rounded-xs bg-sunk px-1.5 py-0.5 text-tiny font-medium text-ink-soft">Trying</span>
                                            )}
                                            {theme.custom && (
                                                <span className="rounded-xs bg-sunk px-1.5 py-0.5 text-tiny font-medium text-ink-soft">Custom</span>
                                            )}
                                        </div>
                                    </div>
                                    <p className="mt-1 line-clamp-2 text-note text-ink-soft">{theme.description}</p>
                                    <div className="mt-3">
                                        <ThemePreview theme={themeAppearance(theme)} previewUrl={theme.previewUrl} />
                                    </div>
                                    <p className="mt-2 text-tiny text-ink-mute">{facts}</p>
                                    <div className="mt-3 flex flex-wrap items-center gap-2">
                                        <Button
                                            small
                                            disabled={safeMode}
                                            title={safeMode ? "Leave safe mode before previewing a theme." : undefined}
                                            onClick={() => {
                                                setActionError(undefined);

                                                if (trying) {
                                                    endPreview();
                                                } else {
                                                    startPreview(themeAppearance(theme));

                                                    announce(`Trying ${theme.name} in this browser for up to 30 `
                                                        + "minutes");
                                                }
                                            }}
                                        >
                                            {trying ? "End try" : "Try it"}
                                        </Button>
                                        {active ? (
                                            <Button
                                                small
                                                tone="quiet"
                                                busy={deactivate.isPending}
                                                onClick={() => deactivate.mutate()}
                                            >
                                                Deactivate
                                            </Button>
                                        ) : (
                                            <Button
                                                small
                                                tone="quiet"
                                                busy={activate.isPending && activate.variables === theme.versionId}
                                                disabled={state.data === undefined}
                                                onClick={() => activate.mutate(theme.versionId)}
                                            >
                                                Activate
                                            </Button>
                                        )}
                                        <Button
                                            small
                                            tone="quiet"
                                            icon="download"
                                            busy={exporting === theme.versionId}
                                            onClick={() => void exportTheme(theme)}
                                        >
                                            Export
                                        </Button>
                                    </div>
                                </li>
                            );
                        })}
                    </ul>
                )}
            </Section>
        </div>
    );
}
