import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {overviewQuery} from "./recovery-queries";
import {buildSettings, draftSettings, findProblem, MODES, type SettingsDraft} from "./recovery-state";

type Settings = Schema<"RecoverySettings">;

interface DialogProps {
    readonly settings: Settings;
    readonly onClose: () => void;
}

export function SettingsDialog({settings, onClose}: DialogProps): ReactElement {
    const client = useQueryClient();
    const announce = useToast();
    const [draft, setDraft] = useState<SettingsDraft>(() => draftSettings(settings));
    const problem: string | undefined = findProblem(draft);

    const save = useMutation({
        mutationFn: () => unwrap(api.PUT("/recovery/settings", {body: buildSettings(draft)})),
        onSuccess: saved => {
            client.setQueryData(overviewQuery.queryKey, saved);
            announce("Backup settings saved");

            onClose();
        },
        onError: async error => {
            if (isCode(error, "recovery_settings_changed")) {
                const latest = await client.fetchQuery({...overviewQuery, staleTime: 0});

                setDraft(draftSettings(latest.settings));
            }
        },
        onSettled: () => client.invalidateQueries({queryKey: ["recovery"]}),
    });

    const conflicted: boolean = isCode(save.error, "recovery_settings_changed");

    function change(update: Partial<SettingsDraft>): void {
        setDraft(previous => ({...previous, ...update}));
    }

    return (
        <Dialog open title="Change backup settings" onClose={onClose}>
            <Form
                action="Save settings"
                busy={save.isPending}
                blocked={problem !== undefined}
                error={conflicted ? null : save.error}
                onSubmit={() => save.mutate()}
                onCancel={onClose}
            >
                {conflicted && (
                    <Callout tone="warning">
                        Somebody else changed these settings first. The form now shows their version, so make your
                        changes again.
                    </Callout>
                )}
                <Field label="Backups">
                    {links => (
                        <Select
                            {...links}
                            value={draft.mode}
                            onChange={event => change({mode: event.target.value as Settings["mode"]})}
                        >
                            {Object.entries(MODES).map(([value, text]) => (
                                <option key={value} value={value}>{text}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                {draft.mode === "managed" && (
                    <>
                        <Field
                            label="Schedule"
                            hint="Minute, hour, day, month, and weekday. 0 3 * * 0 is Sunday at 03:00."
                        >
                            {links => (
                                <Input
                                    {...links}
                                    code
                                    value={draft.schedule}
                                    onChange={event => change({schedule: event.target.value})}
                                />
                            )}
                        </Field>
                        <Field label="Time zone" hint="An IANA name, such as Australia/Sydney.">
                            {links => (
                                <Input
                                    {...links}
                                    value={draft.timeZone}
                                    onChange={event => change({timeZone: event.target.value})}
                                />
                            )}
                        </Field>
                        <Field
                            label="Backups to keep"
                            hint="For each destination. A failed backup never replaces a good one."
                        >
                            {links => (
                                <Input
                                    {...links}
                                    inputMode="numeric"
                                    value={draft.keep}
                                    onChange={event => change({keep: event.target.value})}
                                />
                            )}
                        </Field>
                    </>
                )}
                {draft.mode !== "disabled" && (
                    <Field
                        label="Warn after hours"
                        hint="Time since the last success. Allow more than the longest gap between two backups."
                    >
                        {links => (
                            <Input
                                {...links}
                                inputMode="numeric"
                                value={draft.overdueHours}
                                onChange={event => change({overdueHours: event.target.value})}
                            />
                        )}
                    </Field>
                )}
                {problem !== undefined && <p className="text-note text-fail">{problem}</p>}
            </Form>
        </Dialog>
    );
}
