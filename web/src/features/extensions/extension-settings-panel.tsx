import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Switch} from "@/ui/field";
import {Callout, Failure, Pending} from "@/ui/notice";
import {SettingRow, SettingsSection} from "@/ui/settings-layout";
import {useToast} from "@/ui/toast";

import {extensionStateQuery, useExtensionRefresh} from "./extension-queries";

interface PendingChange {
    readonly enabled?: boolean;
    readonly signaturesRequired?: boolean;
}

/** Installation switches for extensions, signatures, and the environment override. */
export function ExtensionSettingsPanel(): ReactElement {
    const state = useQuery(extensionStateQuery);
    const client = useQueryClient();
    const refresh = useExtensionRefresh();
    const announce = useToast();
    const [pending, setPending] = useState<PendingChange | undefined>();
    const [conflict, setConflict] = useState(false);

    const update = useMutation({
        mutationFn: (change: PendingChange) => {
            if (state.data === undefined) {
                return Promise.reject(new Error("The extension settings have not loaded yet."));
            }

            return unwrap(api.PUT("/extensions/state", {body: {revision: state.data.revision, ...change}}));
        },
        onSuccess: async updated => {
            client.setQueryData(extensionStateQuery.queryKey, updated);
            setPending(undefined);
            setConflict(false);
            await refresh();
            announce("Extension settings saved");
        },
        onError: error => {
            if (error instanceof Error && error.message.includes("changed since you read")) {
                setConflict(true);
            }
        },
    });

    if (state.data === undefined && state.error !== null) {
        return <Failure error={state.error} subject="the extension settings" retry={state.refetch} />;
    }

    if (state.data === undefined) {
        return <Pending rows={4} label="Loading extension settings" />;
    }

    const current: Schema<"ExtensionState"> = state.data;
    const busy: boolean = update.isPending;

    function ask(change: PendingChange): void {
        update.reset();
        setConflict(false);
        setPending(change);
    }

    function titleFor(change: PendingChange | undefined): string {
        if (change === undefined) {
            return "Change extension settings";
        }

        if (change.enabled === false) {
            return "Turn all extensions off?";
        }

        if (change.enabled === true) {
            return "Turn extensions on?";
        }

        return change.signaturesRequired === true ? "Require signed packages?" : "Stop requiring signed packages?";
    }

    return (
        <div>
            <SettingsSection
                title="Availability and trust"
                note="Applies to the whole installation and is recorded in the audit log."
            >
                <div>
                    {current.environmentDisabled && (
                        <div className="mb-5">
                            <Callout tone="warning">
                                <p className="font-medium">This server process was started with RUNTIME_EXTENSIONS=off</p>
                                <p className="mt-1">
                                    Extensions are off on this server even when the stored setting below is on. Remove
                                    that environment variable from the server and restart it to use extensions here.
                                    The API, sign-in, dashboard and these controls keep working.
                                </p>
                            </Callout>
                        </div>
                    )}
                    {!current.enabled && (
                        <div className="mb-5">
                            <Callout>
                                <p>
                                    Extensions are switched off for this installation. No theme or plugin loads, package
                                    files are not served, and plugin schedules and events make no progress. Packages,
                                    themes, settings and stored data remain for when you turn them back on.
                                </p>
                            </Callout>
                        </div>
                    )}
                    <SettingRow
                        label="Extensions are enabled"
                        note="Off stops every theme and plugin. Packages, settings, and stored data are kept."
                    >
                        <Switch
                            label="Extensions are enabled"
                            checked={current.enabled}
                            disabled={busy}
                            onChange={next => ask({enabled: next})}
                        />
                    </SettingRow>
                    <SettingRow
                        label="Require signed packages"
                        note="Only packages signed with a trusted publisher key can be installed."
                    >
                        <Switch
                            label="Require signed packages"
                            checked={current.signaturesRequired}
                            disabled={busy}
                            onChange={next => ask({signaturesRequired: next})}
                        />
                    </SettingRow>
                    <p className="mt-4 text-note text-ink-mute">
                        {current.effectiveEnabled
                            ? "Extensions are effective on this server."
                            : "Extensions are not effective on this server."}
                        {current.changedAt !== undefined && current.changedBy !== undefined
                            ? ` Last changed ${new Date(current.changedAt).toLocaleString("en-AU")}`
                                + ` by ${current.changedBy.name}.`
                            : ""}
                    </p>
                </div>
            </SettingsSection>

            <Dialog
                open={pending !== undefined}
                title={titleFor(pending)}
                summary="This change affects everyone who uses this installation."
                onClose={() => {
                    setPending(undefined);
                    update.reset();
                }}
            >
                {pending !== undefined && (
                    <Form
                        action={pending.enabled === false ? "Turn off extensions" : "Save"}
                        tone={pending.enabled === false ? "danger" : "primary"}
                        busy={update.isPending}
                        error={update.error}
                        onSubmit={() => update.mutate(pending)}
                        onCancel={() => {
                            setPending(undefined);
                            update.reset();
                        }}
                    >
                        {conflict && (
                            <Callout tone="warning">
                                <p>
                                    Somebody changed the extension settings since this page loaded. Load their version,
                                    then choose again.
                                </p>
                                <Button
                                    small
                                    className="mt-2"
                                    icon="restart"
                                    onClick={() => {
                                        void state.refetch().then(() => {
                                            setConflict(false);
                                            setPending(undefined);
                                            update.reset();
                                        });
                                    }}
                                >
                                    Load the latest settings
                                </Button>
                            </Callout>
                        )}
                        {pending.enabled === false && (
                            <p>
                                Themes and plugin pages stop loading for every person and workspace, and plugin events
                                and schedules pause. Package files are no longer served. No package, activation, setting
                                or stored data is deleted, so turning extensions back on restores what you had.
                            </p>
                        )}
                        {pending.enabled === true && (
                            <p>
                                The active theme, if any, applies again and installed plugin activations resume serving
                                their pages. Package files are served again.
                            </p>
                        )}
                        {pending.signaturesRequired === true && (
                            <p>
                                Future installations and updates must be signed by a publisher key trusted here.
                                Unsigned archives and archives signed by an untrusted key are refused. Packages that are
                                already installed are not removed.
                            </p>
                        )}
                        {pending.signaturesRequired === false && (
                            <p>
                                Unsigned packages and packages signed by untrusted keys can be installed again after an
                                explicit acknowledgement for each installation. Their signatures are still shown during
                                inspection.
                            </p>
                        )}
                    </Form>
                )}
            </Dialog>
        </div>
    );
}
