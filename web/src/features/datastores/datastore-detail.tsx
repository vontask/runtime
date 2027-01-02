import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {DetailPane} from "@/ui/detail-pane";
import {Dialog, Form} from "@/ui/dialog";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {bindingsQuery, operationsQuery, outputsQuery, type Datastore, type DatastoreOutput} from "./datastore-queries";
import {nameEngine} from "./engine-name";
import {BindDialog, OperateDialog, OutputDialog, RotateDialog} from "./output-dialogs";

type DetailIntent =
    | {readonly kind: "output"; readonly output?: DatastoreOutput}
    | {readonly kind: "rotate"; readonly output: DatastoreOutput}
    | {readonly kind: "bind"}
    | {readonly kind: "operate"};

export function DatastoreDetail(
    {datastore, onClose}: {readonly datastore: Datastore; readonly onClose: () => void},
): ReactElement {
    const {id, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const outputs = useQuery(outputsQuery(id, datastore.id));
    const bindings = useQuery(bindingsQuery(id, datastore.id));
    const operations = useQuery(operationsQuery(id, datastore.id));
    const [intent, setIntent] = useState<DetailIntent>();
    const [unbinding, setUnbinding] = useState<string>();
    const [revealed, setRevealed] = useState<{readonly name: string; readonly value: string}>();
    const writable: boolean = can("datastore.create", {scopeId: datastore.scopeId});
    const revealable: boolean = can("datastore.reveal", {scopeId: datastore.scopeId});

    const reveal = useMutation({
        mutationFn: (name: string) => unwrap(api.POST(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/outputs/{outputName}/reveal",
            {params: {path: {workspaceId: id, datastoreId: datastore.id, outputName: name}}},
        )),
        onSuccess: result => setRevealed({name: result.name, value: result.value}),
    });

    const unbind = useMutation({
        mutationFn: (bindingId: string) => settle(api.DELETE(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/bindings/{bindingId}",
            {params: {path: {workspaceId: id, datastoreId: datastore.id, bindingId}}},
        )),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "datastore", datastore.id]});
            setUnbinding(undefined);
            announce("Access removed");
        },
    });

    return (
        <DetailPane
            title={datastore.name}
            summary={`${nameEngine(datastore.engine)} · ${datastore.driver}`}
            onClose={onClose}
        >
            <p className="text-ink-soft">
                Owned by {datastore.ownerName}. Endpoint{" "}
                <span className="font-mono text-code">
                    {datastore.endpoint.host ?? "not recorded"}
                    {datastore.endpoint.port !== undefined && `:${datastore.endpoint.port}`}
                    {datastore.endpoint.database !== undefined && `/${datastore.endpoint.database}`}
                </span>
                .
            </p>

            <Section
                title="Outputs"
                note="The values applications need to connect."
                actions={writable && (
                    <Button small icon="add" onClick={() => setIntent({kind: "output"})}>Add output</Button>
                )}
            >
                {outputs.isPending && <Pending rows={2} />}
                {outputs.error !== null && <Failure error={outputs.error} subject="outputs" />}
                {outputs.data !== undefined && outputs.data.length === 0 && (
                    <p className="text-ink-mute">
                        No outputs yet. Add the host, port, user, and password an application needs.
                    </p>
                )}
                {outputs.data !== undefined && outputs.data.length > 0 && (
                    <ul aria-label="Outputs" className="border-t border-edge">
                        {outputs.data.map(output => (
                            <li key={output.name} className="flex items-start gap-3 border-b border-rule py-2">
                                <div className="min-w-0 flex-1">
                                    <p>
                                        <span className="font-mono text-code font-semibold">{output.name}</span>
                                        <span className="ml-2 text-note text-ink-mute">
                                            {output.secret ? "Secret" : "Public"} · v{output.latestVersion}
                                        </span>
                                    </p>
                                    <p className="break-all text-ink-soft">
                                        {revealed?.name === output.name
                                            ? <code className="font-mono text-code">{revealed.value}</code>
                                            : output.value ?? "Hidden"}
                                    </p>
                                </div>
                                <Menu trigger={
                                    <Button tone="quiet" icon="more" aria-label={`Actions for ${output.name}`} />
                                }>
                                    {revealable && (
                                        <Item icon="reveal" onSelect={() => reveal.mutate(output.name)}>
                                            Reveal value
                                        </Item>
                                    )}
                                    {writable && (
                                        <Item icon="draft" onSelect={() => setIntent({kind: "output", output})}>
                                            Replace value
                                        </Item>
                                    )}
                                    {writable && (
                                        <Item icon="restart" onSelect={() => setIntent({kind: "rotate", output})}>
                                            Rotate
                                        </Item>
                                    )}
                                </Menu>
                            </li>
                        ))}
                    </ul>
                )}
                {reveal.error !== null && <p className="mt-2 text-fail">{reveal.error.message}</p>}
            </Section>

            <Section
                title="Used by"
                note="Each application keeps the versions it was given."
                actions={writable && (
                    <Button small icon="add" onClick={() => setIntent({kind: "bind"})}>Give access</Button>
                )}
            >
                {bindings.isPending && <Pending rows={2} />}
                {bindings.error !== null && <Failure error={bindings.error} subject="who uses it" />}
                {bindings.data !== undefined && bindings.data.length === 0 && (
                    <p className="text-ink-mute">Nothing uses this database yet.</p>
                )}
                {bindings.data !== undefined && bindings.data.length > 0 && (
                    <ul aria-label="Used by" className="border-t border-edge">
                        {bindings.data.map(binding => (
                            <li key={binding.id} className="flex items-start gap-3 border-b border-rule py-2">
                                <div className="min-w-0 flex-1">
                                    <p><ScopeLink scopeId={binding.scopeId} /></p>
                                    <p className="text-note text-ink-mute">
                                        {binding.environmentId === undefined
                                            ? "Every environment"
                                            : "One environment"}
                                    </p>
                                    {binding.items.map(item => (
                                        <p
                                            key={`${item.kind}-${item.path}`}
                                            className="font-mono text-code break-all"
                                        >
                                            {item.output} → {item.kind} {item.path} @v{item.pinnedVersion}
                                        </p>
                                    ))}
                                </div>
                                {writable && (
                                    <Button
                                        small
                                        tone="quiet"
                                        icon="remove"
                                        aria-label="Remove access"
                                        onClick={() => setUnbinding(binding.id)}
                                    />
                                )}
                            </li>
                        ))}
                    </ul>
                )}
            </Section>

            <Section
                title="Driver operations"
                note="Create, archive, or rotate databases and accounts through the driver."
                actions={writable && (
                    <Button small icon="start" onClick={() => setIntent({kind: "operate"})}>Run operation</Button>
                )}
            >
                {operations.error !== null && <Failure error={operations.error} subject="operations" />}
                {operations.data !== undefined && operations.data.length > 0 && (
                    <ul aria-label="Operations" className="border-t border-edge">
                        {operations.data.map(operation => (
                            <li key={operation.id} className="border-b border-rule py-2">
                                <p>{operation.action} · {operation.state}</p>
                                <p className="text-note break-words text-ink-mute">
                                    {operation.database} · {operation.account} · <Moment at={operation.createdAt} />
                                </p>
                            </li>
                        ))}
                    </ul>
                )}
                {operations.data !== undefined && operations.data.length === 0 && (
                    <p className="text-ink-mute">No driver operations have run.</p>
                )}
            </Section>

            <Dialog open={unbinding !== undefined} title="Remove access?" onClose={() => setUnbinding(undefined)}>
                <Form
                    action="Remove access"
                    tone="danger"
                    busy={unbind.isPending}
                    error={unbind.error}
                    onSubmit={() => unbinding !== undefined && unbind.mutate(unbinding)}
                    onCancel={() => setUnbinding(undefined)}
                >
                    <p className="text-ink-soft">
                        The application no longer receives these values at its next deployment. The database keeps its
                        data.
                    </p>
                </Form>
            </Dialog>
            {intent?.kind === "output" && (
                <OutputDialog
                    datastoreId={datastore.id}
                    output={intent.output}
                    onClose={() => setIntent(undefined)}
                />
            )}
            {intent?.kind === "rotate" && (
                <RotateDialog
                    datastoreId={datastore.id}
                    output={intent.output}
                    onClose={() => setIntent(undefined)}
                />
            )}
            {intent?.kind === "bind" && (
                <BindDialog
                    datastoreId={datastore.id}
                    outputs={outputs.data ?? []}
                    onClose={() => setIntent(undefined)}
                />
            )}
            {intent?.kind === "operate" && (
                <OperateDialog datastoreId={datastore.id} onClose={() => setIntent(undefined)} />
            )}
        </DetailPane>
    );
}
