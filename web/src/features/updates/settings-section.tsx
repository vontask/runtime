import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {DateField} from "@/ui/date-field";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {formatExact} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {Fact} from "./update-parts";
import {settingsQuery} from "./update-queries";
import {
    buildSettings,
    CHANNELS,
    describeWindow,
    draftSettings,
    findProblem,
    isReplacing,
    POLICIES,
    titled,
    WEEKDAYS,
    type SettingsDraft,
    type WindowDraft,
} from "./update-state";

type Settings = Schema<"UpdateSettings">;

export function SettingsSection(): ReactElement {
    const {data, error, refetch} = useQuery(settingsQuery);
    const [editing, setEditing] = useState(false);

    return (
        <Section
            title="Update settings"
            actions={data !== undefined && <Button onClick={() => setEditing(true)}>Change settings</Button>}
        >
            {data === undefined && error !== null && !isReplacing(error) && (
                <Failure error={error} subject="the update settings" retry={refetch} />
            )}
            {data === undefined && error === null && <Pending rows={3} />}
            {data !== undefined && <Summary settings={data} />}
            {editing && data !== undefined && <SettingsDialog settings={data} onClose={() => setEditing(false)} />}
        </Section>
    );
}

function Summary({settings}: {readonly settings: Settings}): ReactElement {
    const {pin, windows, timeZone, changedAt, changedBy} = settings;

    return (
        <dl className="border-t border-edge">
            <Fact label="Channel">{CHANNELS[settings.channel]}</Fact>
            <Fact label="Automatic updates">{POLICIES[settings.automatic]}</Fact>
            <Fact label="Pinned version">
                {pin === undefined ? "None" : pin.version}
                {pin?.untilChannelRelease === true && ", until the channel has a release above it"}
            </Fact>
            <Fact label="Maintenance windows">
                {windows.length === 0 ? "None, so automatic updates may begin at any time" : (
                    <ul>
                        {windows.map((window, index) => <li key={index}>{describeWindow(window)}</li>)}
                        <li className="text-ink-mute">
                            Times in {timeZone}
                            {settings.nextWindowAt !== undefined
                                && `. The next window opens ${formatExact(settings.nextWindowAt)}`}
                        </li>
                    </ul>
                )}
            </Fact>
            <Fact label="Batches">
                Up to {settings.batchSize} at a time, each healthy for {settings.settleSeconds} s before the next
            </Fact>
            <Fact label="Failure limit">Failed machines that stop an update: {settings.failureLimit}</Fact>
            <Fact label="Database copy">Days kept after a successful update: {settings.snapshotDays}</Fact>
            {changedAt !== undefined && (
                <Fact label="Last changed">
                    {formatExact(changedAt)}{changedBy !== undefined && ` by ${changedBy.name}`}
                </Fact>
            )}
        </dl>
    );
}

interface DialogProps {
    readonly settings: Settings;
    readonly onClose: () => void;
}

const NUMBERS = [
    {key: "batchSize", label: "Machines in a batch"},
    {key: "failureLimit", label: "Failed machines that stop an update"},
    {key: "settleSeconds", label: "Seconds a batch must stay healthy"},
    {key: "snapshotDays", label: "Days to keep the database copy"},
] as const;

const NEW_WINDOW: WindowDraft = {days: ["sunday"], start: "03:00", minutes: "120"};

function SettingsDialog({settings, onClose}: DialogProps): ReactElement {
    const client = useQueryClient();
    const announce = useToast();
    const [draft, setDraft] = useState<SettingsDraft>(() => draftSettings(settings));
    const problem: string | undefined = findProblem(draft);

    const save = useMutation({
        mutationFn: () => unwrap(api.PUT("/updates/settings", {body: buildSettings(draft)})),
        onSuccess: saved => {
            client.setQueryData(settingsQuery.queryKey, saved);
            announce("Update settings saved");

            onClose();
        },
        onError: async error => {
            if (isCode(error, "update_settings_changed")) {
                const latest: Settings = await client.fetchQuery({...settingsQuery, staleTime: 0});

                setDraft(draftSettings(latest));
            }
        },
        onSettled: () => client.invalidateQueries({queryKey: ["updates"]}),
    });

    const conflicted: boolean = isCode(save.error, "update_settings_changed");

    function change(update: Partial<SettingsDraft>): void {
        setDraft(previous => ({...previous, ...update}));
    }

    function alter(index: number, update: Partial<WindowDraft>): void {
        change({windows: draft.windows.map((window, at) => at === index ? {...window, ...update} : window)});
    }

    return (
        <Dialog open wide title="Change update settings" onClose={onClose}>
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
                <Field label="Channel">
                    {links => (
                        <Select
                            {...links}
                            value={draft.channel}
                            onChange={event => change({channel: event.target.value as Settings["channel"]})}
                        >
                            {Object.entries(CHANNELS).map(([value, text]) => (
                                <option key={value} value={value}>{text}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Automatic updates">
                    {links => (
                        <Select
                            {...links}
                            value={draft.automatic}
                            onChange={event => change({automatic: event.target.value as Settings["automatic"]})}
                        >
                            {Object.entries(POLICIES).map(([value, text]) => (
                                <option key={value} value={value}>{text}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Pinned version" hint="Leave empty to follow the channel. Older versions are refused.">
                    {links => (
                        <Input
                            {...links}
                            code
                            value={draft.pinned}
                            onChange={event => change({pinned: event.target.value})}
                        />
                    )}
                </Field>
                {draft.pinned.trim() !== "" && (
                    <Checkbox
                        label="End the pin when the channel has a release above it"
                        checked={draft.untilRelease}
                        onChange={untilRelease => change({untilRelease})}
                    />
                )}
                <Field label="Time zone" hint="An IANA name, used by every window.">
                    {links => (
                        <Input
                            {...links}
                            value={draft.timeZone}
                            onChange={event => change({timeZone: event.target.value})}
                        />
                    )}
                </Field>
                <fieldset className="grid gap-3">
                    <legend className="mb-1.5 font-medium">Maintenance windows</legend>
                    {draft.windows.map((window, index) => (
                        <fieldset key={index} className="grid gap-2 border-b border-rule pb-3">
                            <legend className="sr-only">Window {index + 1}</legend>
                            <div className="flex flex-wrap gap-x-4">
                                {WEEKDAYS.map(day => (
                                    <Checkbox
                                        key={day}
                                        label={titled(day)}
                                        checked={window.days.includes(day)}
                                        onChange={checked => alter(index, {
                                            days: checked
                                                ? [...window.days, day]
                                                : window.days.filter(other => other !== day),
                                        })}
                                    />
                                ))}
                            </div>
                            <div className="flex flex-wrap items-end gap-3">
                                <div className="w-32">
                                    <Field label="Start">
                                        {links => (
                                            <DateField
                                                {...links}
                                                mode="time"
                                                value={window.start}
                                                onChange={start => alter(index, {start})}
                                            />
                                        )}
                                    </Field>
                                </div>
                                <div className="w-32">
                                    <Field label="Minutes">
                                        {links => (
                                            <Input
                                                {...links}
                                                inputMode="numeric"
                                                value={window.minutes}
                                                onChange={event => alter(index, {minutes: event.target.value})}
                                            />
                                        )}
                                    </Field>
                                </div>
                                <Button
                                    tone="quiet"
                                    icon="remove"
                                    onClick={() => change({windows: draft.windows.filter((_, at) => at !== index)})}
                                >
                                    Remove window
                                </Button>
                            </div>
                        </fieldset>
                    ))}
                    <div>
                        <Button
                            small
                            icon="add"
                            disabled={draft.windows.length >= 14}
                            onClick={() => change({windows: [...draft.windows, NEW_WINDOW]})}
                        >
                            Add window
                        </Button>
                    </div>
                </fieldset>
                <div className="grid gap-4 sm:grid-cols-2">
                    {NUMBERS.map(({key, label}) => (
                        <Field key={key} label={label}>
                            {links => (
                                <Input
                                    {...links}
                                    inputMode="numeric"
                                    value={draft[key]}
                                    onChange={event => change({[key]: event.target.value})}
                                />
                            )}
                        </Field>
                    ))}
                </div>
                {problem !== undefined && <p className="text-note text-fail">{problem}</p>}
            </Form>
        </Dialog>
    );
}
