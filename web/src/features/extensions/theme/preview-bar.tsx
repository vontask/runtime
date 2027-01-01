import {useMutation, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {Button} from "@/ui/button";
import {useToast} from "@/ui/toast";

import {extensionStateQuery, useExtensionRefresh} from "../extension-queries";
import {useThemePreview} from "./theme-provider";

function endTime(expiresAt: number): string {
    return new Intl.DateTimeFormat("en-AU", {hour: "2-digit", minute: "2-digit"}).format(new Date(expiresAt));
}

function minutesLeft(expiresAt: number, now: number): number {
    return Math.max(0, Math.ceil((expiresAt - now) / 60_000));
}

/** The bar shown while a browser-local theme preview is active, with the choice to keep or end it. */
export function PreviewBar(): ReactElement | null {
    const {preview, draft, endPreview, endDraft} = useThemePreview();
    const [now, setNow] = useState<number>(() => Date.now());
    const state = useQuery({...extensionStateQuery, enabled: preview !== undefined});
    const refresh = useExtensionRefresh();
    const announce = useToast();

    const keep = useMutation({
        mutationFn: (revision: number) => {
            const versionId: string | undefined = preview?.theme.versionId;

            if (versionId === undefined) {
                return Promise.reject(new Error("This preview has no installed version to activate."));
            }

            return unwrap(api.POST("/extensions/themes/{versionId}/activate", {
                params: {path: {versionId}},
                body: {revision},
            }));
        },
        onSuccess: async () => {
            endPreview();
            await refresh();
            announce("Theme activated for the installation");
        },
    });

    if (draft !== undefined) {
        return (
            <aside
                aria-label="Theme preview"
                className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 border-b border-rule bg-sunk px-4 py-1.5 text-note text-ink-soft sm:px-6 sm:py-2.5"
            >
                <span className="min-w-0 flex-1">
                    <strong className="font-semibold text-ink">Previewing unsaved changes.</strong>
                    <span className="hidden sm:inline">
                        {" This draft applies only in this browser and is not saved until you create a new version."}
                    </span>
                </span>
                <Button small tone="quiet" onClick={endDraft}>Stop preview</Button>
            </aside>
        );
    }

    if (preview === undefined) {
        return null;
    }

    const name: string = preview.theme.name ?? preview.theme.packageId ?? "this theme";

    return (
        <aside
            aria-label="Theme preview"
            data-theme-preview="true"
            className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 border-b border-rule bg-sunk px-4 py-1.5 text-note text-ink-soft sm:px-6 sm:py-2.5"
        >
            <span className="flex min-w-0 flex-1 items-center gap-2.5">
                <span aria-hidden="true" className="size-2 shrink-0 rounded-full bg-here" />
                <span className="min-w-0">
                    <strong className="font-semibold text-ink">{`Trying ${name}.`}</strong>
                    <span className="hidden sm:inline">
                        {` This preview applies only in this browser and ends at ${endTime(preview.expiresAt)} `}
                        {`(${minutesLeft(preview.expiresAt, now)} min).`}
                    </span>
                </span>
            </span>
            <span className="flex flex-wrap items-center gap-2">
                {keep.isError && (
                    <span role="alert" className="text-fail">
                        {keep.error instanceof Error ? keep.error.message : "The theme could not be activated."}
                    </span>
                )}
                <Button
                    small
                    tone="primary"
                    busy={keep.isPending}
                    disabled={state.data === undefined}
                    onClick={() => {
                        if (state.data !== undefined) {
                            keep.mutate(state.data.revision);
                        }
                    }}
                    onMouseEnter={() => setNow(Date.now())}
                >
                    Keep theme
                </Button>
                <Button
                    small
                    tone="quiet"
                    onClick={() => {
                        endPreview();
                        setNow(Date.now());
                    }}
                >
                    End preview
                </Button>
            </span>
        </aside>
    );
}
