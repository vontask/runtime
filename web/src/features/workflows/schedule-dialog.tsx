import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {useToast} from "@/ui/toast";

import {describeCron} from "./workflow-text";

type WorkflowSchedule = Schema<"WorkflowSchedule">;

const EXAMPLES: readonly string[] = ["0 * * * *", "0 3 * * *", "0 3 * * 1", "0 3 1 * *"];

const ZONES: readonly string[] = ["UTC", ...Intl.supportedValuesOf("timeZone").filter(zone => zone !== "UTC")];

interface ScheduleProps {
    readonly workflowId: string;
    /** The schedule to edit. Without one, the dialog creates a schedule. */
    readonly schedule?: WorkflowSchedule;
    readonly onClose: () => void;
}

export function ScheduleDialog({workflowId, schedule, onClose}: ScheduleProps): ReactElement {
    const {id} = useWorkspace();
    const [cron, setCronText] = useState(schedule?.cron ?? "0 3 * * *");
    const [timeZone, setTimeZone] = useState(schedule?.timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone);
    const [missedRun, setMissedRun] = useState<Schema<"WorkflowMissedRun">>(schedule?.missedRun ?? "skip");
    const [overlap, setOverlapRule] = useState<Schema<"WorkflowOverlap">>(schedule?.overlap ?? "skip");
    const [enabled, setEnabledState] = useState(schedule?.enabled ?? true);
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => {
            const body = {cron: cron.trim(), timeZone: timeZone.trim(), missedRun, overlap, enabled};

            return schedule === undefined
                ? unwrap(api.POST("/workspaces/{workspaceId}/workflows/{workflowId}/schedules", {
                    params: {path: {workspaceId: id, workflowId}},
                    body,
                }))
                : unwrap(api.PUT("/workspaces/{workspaceId}/workflow-schedules/{scheduleId}", {
                    params: {path: {workspaceId: id, scheduleId: schedule.id}},
                    body,
                }));
        },
        onSuccess: async () => {
            announce(schedule === undefined ? "Schedule created" : "Schedule saved");

            onClose();

            await client.invalidateQueries({queryKey: [id, "workflow"]});
        },
    });

    return (
        <Dialog
            open
            title={schedule === undefined ? "New schedule" : "Edit schedule"}
            summary="Runs the workflow by itself, with your permissions."
            onClose={onClose}
        >
            <Form
                action={schedule === undefined ? "Create schedule" : "Save schedule"}
                busy={mutation.isPending}
                blocked={cron.trim() === "" || timeZone.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Repeats">
                    {links => (
                        <Select
                            {...links}
                            value={EXAMPLES.includes(cron) ? cron : ""}
                            onChange={event => setCronText(event.target.value)}
                        >
                            <option value="" disabled>Custom</option>
                            {EXAMPLES.map(item => <option key={item} value={item}>{describeCron(item)}</option>)}
                        </Select>
                    )}
                </Field>
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Cron expression" hint="Minute, hour, day of the month, month, and day of the week.">
                        {links => (
                            <Input
                                {...links}
                                code
                                maxLength={200}
                                value={cron}
                                onChange={event => setCronText(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Time zone" hint="For example, Europe/Berlin.">
                        {links => (
                            <>
                                <Input
                                    {...links}
                                    list={`${links.id}-zones`}
                                    maxLength={100}
                                    value={timeZone}
                                    onChange={event => setTimeZone(event.target.value)}
                                />
                                <datalist id={`${links.id}-zones`}>
                                    {ZONES.map(zone => <option key={zone} value={zone} />)}
                                </datalist>
                            </>
                        )}
                    </Field>
                </div>
                <Field label="If the previous run is still going">
                    {links => (
                        <Select
                            {...links}
                            value={overlap}
                            onChange={event => setOverlapRule(event.target.value as Schema<"WorkflowOverlap">)}
                        >
                            <option value="skip">Skip the new run</option>
                            <option value="cancel">Cancel the previous run and start the new one</option>
                        </Select>
                    )}
                </Field>
                <Field label="If the Runtime server was unavailable at that time">
                    {links => (
                        <Select
                            {...links}
                            value={missedRun}
                            onChange={event => setMissedRun(event.target.value as Schema<"WorkflowMissedRun">)}
                        >
                            <option value="skip">Wait for the next time</option>
                            <option value="run_once">Run once when it is back</option>
                        </Select>
                    )}
                </Field>
                <Checkbox label="Enabled" checked={enabled} onChange={setEnabledState} />
            </Form>
        </Dialog>
    );
}
