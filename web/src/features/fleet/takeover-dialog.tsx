import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {instancesQuery, manifestQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Select} from "@/ui/field";
import {Callout, Failure, Pending} from "@/ui/notice";
import {useToast} from "@/ui/toast";

type Retained = Schema<"RetainedData">;
type Instance = Schema<"Instance">;

/** Lists the instances that could receive a volume. Only one on the same machine can, and none before it is stopped. */
export function listReceivers(
    instances: readonly Instance[],
    {agentId, applicationId}: Pick<Retained, "agentId" | "applicationId">,
    can: Workspace["can"],
): readonly Instance[] {
    function rank(instance: Instance): number {
        return Number(instance.applicationId !== applicationId) * 2 + Number(instance.desired.running);
    }

    return instances
        .filter(({desired, observed, environmentId, ...instance}) => {
            const place = {scopeId: instance.applicationId, environmentId};

            return instance.agentId === agentId
                && !desired.removed
                && desired.releaseId !== undefined
                && observed.state !== "managed"
                && can("instance.control", place)
                && can("file.write", place);
        })
        .toSorted((left, right) => rank(left) - rank(right) || left.name.localeCompare(right.name));
}

interface DialogProps {
    readonly item: Retained;
    readonly agent: string | undefined;
    readonly onClose: () => void;
}

/** Gives a volume that a removed instance left behind to an instance that exists. */
export function TakeoverDialog({item, agent, onClose}: DialogProps): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {instanceId: sourceId, instanceName, agentId, volumes} = item;
    const [sourceVolume, setSourceVolume] = useState(volumes[0]?.name ?? "");
    const [chosen, setReceiverId] = useState("");
    const [wanted, setTargetVolume] = useState<string>();
    const [replace, setReplaceData] = useState(false);
    const instances = useQuery(instancesQuery(id, {agentId}));
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const receivers: readonly Instance[] = listReceivers(instances.data ?? [], item, can);
    const ready: readonly Instance[] = receivers.filter(({desired}) => !desired.running);
    const receiver: Instance | undefined = ready.find(instance => instance.id === chosen) ?? ready[0];
    const releaseId: string = receiver?.desired.releaseId ?? "";
    const manifest = useQuery({...manifestQuery(id, releaseId), enabled: releaseId !== ""});
    const targets: readonly string[] = (manifest.data?.workload.volumes ?? []).map(({name}) => name);
    const matching: string | undefined = targets.includes(sourceVolume) ? sourceVolume : targets[0];
    const volume: string | undefined = wanted !== undefined && targets.includes(wanted) ? wanted : matching;

    const mutation = useMutation({
        mutationFn: (path: {readonly instanceId: string; readonly volume: string}) => unwrap(api.POST(
            "/workspaces/{workspaceId}/instances/{instanceId}/volumes/{volume}/takeover",
            {
                params: {path: {workspaceId: id, ...path}, header: {"Idempotency-Key": createKey()}},
                body: {sourceInstanceId: sourceId, sourceVolume, replace},
            },
        )),
        onSuccess: ({id: operationId}) => {
            announce(`Takeover of ${sourceVolume} queued for ${receiver?.name ?? "the instance"}`);
            onClose();

            void navigate({
                to: "/$workspace/operations/$operationId",
                params: {workspace: slug, operationId},
                search: previous => ({env: previous.env}),
            });
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "retained"]}),
            client.invalidateQueries({queryKey: [id, "operation"]}),
        ]),
    });

    const error: Error | null = instances.error ?? manifest.error;

    return (
        <Dialog
            open
            title={`Take over a volume of ${instanceName}`}
            summary={`Gives data that is kept on ${agent ?? "its machine"} to another instance there.`}
            onClose={onClose}
        >
            <Form
                action="Take over"
                busy={mutation.isPending}
                blocked={receiver === undefined || volume === undefined || sourceVolume === ""}
                error={mutation.error}
                onSubmit={() => {
                    if (receiver !== undefined && volume !== undefined) {
                        mutation.mutate({instanceId: receiver.id, volume});
                    }
                }}
                onCancel={onClose}
            >
                <Field label="Volume to take over">
                    {links => (
                        <Select {...links} value={sourceVolume} onChange={event => setSourceVolume(event.target.value)}>
                            {volumes.map(({name, bytes}) => (
                                <option key={name} value={name}>
                                    {bytes === undefined ? name : `${name}, ${formatBytes(bytes)}`}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                {instances.data === undefined && error === null && <Pending rows={2} label="Loading instances" />}
                {error !== null && (
                    <Failure
                        error={error}
                        subject="the instances that could receive it"
                        retry={() => Promise.all([instances.refetch(), manifest.refetch()])}
                    />
                )}
                {instances.data !== undefined && ready.length === 0 && (
                    <Callout tone="warning">
                        {receivers.length === 0
                            ? "No instance on this machine can receive the volume. Deploy the application to this "
                                + "agent first, and then stop the new instance."
                            : `Stop the instance that should receive the volume first. Running on this machine: ${
                                receivers.map(({name}) => name).join(", ")}.`}
                    </Callout>
                )}
                {receiver !== undefined && (
                    <Field
                        label="Instance that receives it"
                        hint="Only stopped instances on the same machine can be chosen."
                    >
                        {links => (
                            <Select
                                {...links}
                                value={receiver.id}
                                onChange={event => {
                                    setReceiverId(event.target.value);
                                    setTargetVolume(undefined);
                                }}
                            >
                                {receivers.map(({id: receiverId, name, desired}) => (
                                    <option key={receiverId} value={receiverId} disabled={desired.running}>
                                        {desired.running ? `${name} (running)` : name}
                                    </option>
                                ))}
                            </Select>
                        )}
                    </Field>
                )}
                {receiver !== undefined && manifest.isPending && <Pending rows={1} label="Loading its volumes" />}
                {manifest.data !== undefined && targets.length === 0 && (
                    <Callout tone="warning">
                        The release of {receiver?.name} mounts no volume. Add one to its configuration and deploy it
                        first.
                    </Callout>
                )}
                {receiver !== undefined && volume !== undefined && (
                    <>
                        <Field label="Its volume that is exchanged">
                            {links => (
                                <Select
                                    {...links}
                                    value={volume}
                                    onChange={event => setTargetVolume(event.target.value)}
                                >
                                    {targets.map(name => <option key={name} value={name}>{name}</option>)}
                                </Select>
                            )}
                        </Field>
                        <section aria-label="What happens" className="border-y border-rule py-3">
                            <p>
                                The two volumes change places.{" "}
                                <strong className="font-semibold">{receiver.name}</strong> gets the data that the
                                removed instance left in {sourceVolume}. What {receiver.name} has in {volume} now is
                                kept in its place. Nothing is deleted, so you can exchange them again.
                            </p>
                            <p className="mt-2 text-ink-soft">
                                Only one instance may ever write a volume. That is why the receiving instance has to be
                                stopped, and why Runtime blocks other changes to both until the exchange is done. Start
                                the instance yourself afterwards.
                            </p>
                        </section>
                        <Checkbox
                            label={`Exchange the volumes even if ${volume} holds data`}
                            note="Otherwise the operation fails as soon as it finds any, and changes nothing."
                            checked={replace}
                            onChange={setReplaceData}
                        />
                    </>
                )}
            </Form>
        </Dialog>
    );
}
