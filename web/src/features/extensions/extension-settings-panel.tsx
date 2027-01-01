import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {extensionStateQuery, useExtensionRefresh} from "./extension-queries";

interface SwitchRowProps {
    readonly title: string;
    readonly description: string;
    readonly checked: boolean;
    readonly busy: boolean;
    readonly onChange: (next: boolean) => void;
}

function SwitchRow({title, description, checked, busy, onChange}: SwitchRowProps): ReactElement {
    return (
        <div className="flex items-start justify-between gap-6 border-b border-rule py-4 last:border-b-0">
            <div className="min-w-0">
                <p className="font-medium text-ink">{title}</p>
                <p className="mt-0.5 max-w-2xl text-note text-ink-soft">{description}</p>
            </div>
            <button
                type="button"
                role="switch"
                aria-checked={checked}
                aria-label={title}
                disabled={busy}
                onClick={() => onChange(!checked)}
                className={`relative mt-0.5 inline-flex h-6 w-11 shrink-0 items-center rounded-full p-0.5 transition-colors disabled:opacity-50 ${
                    checked ? "bg-action" : "bg-rule"
                }`}
            >
                <span
                    aria-hidden="true"
                    className={`block size-5 rounded-full bg-raised shadow-float transition-transform ${checked ? "translate-x-5" : "translate-x-0"}`}
                />
            </button>
        </div>
    );
}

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
            <Section
                title="Availability and trust"
                note="These switches apply to the whole installation and are recorded in the audit log."
            >
                <div className="max-w-3xl">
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
                    <SwitchRow
                        title="Extensions are enabled"
                        description={"When off, Runtime behaves as it does without extensions: no theme is applied, no "
                            + "plugin frame is placed, and package files are not served. Installation administration "
                            + "stays available."}
                        checked={current.enabled}
                        busy={busy}
                        onChange={next => ask({enabled: next})}
                    />
                    <SwitchRow
                        title="Require signed packages"
                        description={"When on, only packages signed by a trusted publisher key can be installed. "
                            + "Unsigned packages and packages signed by an untrusted key are refused. Packages "
                            + "already installed remain."}
                        checked={current.signaturesRequired}
                        busy={busy}
                        onChange={next => ask({signaturesRequired: next})}
                    />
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
            </Section>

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
