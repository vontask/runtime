import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Cell, Ledger} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {bindingsQuery, operationsQuery, outputsQuery, type Datastore, type DatastoreOutput} from "./datastore-queries";
import {BindDialog, OperateDialog, OutputDialog, RotateDialog} from "./output-dialogs";

type DetailIntent =
    | {readonly kind: "output"; readonly output?: DatastoreOutput}
    | {readonly kind: "rotate"; readonly output: DatastoreOutput}
    | {readonly kind: "bind"}
    | {readonly kind: "operate"};

export function DetailDialog(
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
        <Dialog
            open
            wide
            title={datastore.name}
            summary={`${datastore.engine} · ${datastore.driver}`}
            onClose={onClose}
        >
            <div className="grid min-h-0 grid-cols-[minmax(0,1fr)] gap-5 overflow-y-auto px-5 pt-1 pb-5">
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
                        <Ledger label="Outputs" columns={["Name", "Kind", "Version", "Value", ""]}>
                            {outputs.data.map(output => (
                                <tr key={output.name}>
                                    <Cell>
                                        <span className="font-mono text-code font-semibold">{output.name}</span>
                                    </Cell>
                                    <Cell label="Kind">{output.secret ? "Secret" : "Public"}</Cell>
                                    <Cell label="Version">v{output.latestVersion}</Cell>
                                    <Cell label="Value">
                                        {revealed?.name === output.name
                                            ? <code className="font-mono text-code break-all">{revealed.value}</code>
                                            : output.value ?? "Hidden"}
                                    </Cell>
                                    <Cell>
                                        <Menu trigger={
                                            <Button
                                                tone="quiet"
                                                icon="more"
                                                aria-label={`Actions for ${output.name}`}
                                            />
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
                                                <Item
                                                    icon="restart"
                                                    onSelect={() => setIntent({kind: "rotate", output})}
                                                >
                                                    Rotate
                                                </Item>
                                            )}
                                        </Menu>
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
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
                        <Ledger label="Used by" columns={["Application or group", "Environment", "Receives", ""]}>
                            {bindings.data.map(binding => (
                                <tr key={binding.id}>
                                    <Cell><ScopeLink scopeId={binding.scopeId} /></Cell>
                                    <Cell label="Environment">
                                        {binding.environmentId === undefined ? "Every environment" : "One environment"}
                                    </Cell>
                                    <Cell label="Receives">
                                        {binding.items.map(item => (
                                            <span
                                                key={`${item.kind}-${item.path}`}
                                                className="block font-mono text-code"
                                            >
                                                {item.output} → {item.kind} {item.path} @v{item.pinnedVersion}
                                            </span>
                                        ))}
                                    </Cell>
                                    <Cell>
                                        {writable && (
                                            <Button
                                                small
                                                tone="quiet"
                                                icon="remove"
                                                aria-label="Remove access"
                                                onClick={() => setUnbinding(binding.id)}
                                            />
                                        )}
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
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
                        <Ledger label="Operations" columns={["Action", "Database", "Account", "State", "When"]}>
                            {operations.data.map(operation => (
                                <tr key={operation.id}>
                                    <Cell>{operation.action}</Cell>
                                    <Cell label="Database">{operation.database}</Cell>
                                    <Cell label="Account">{operation.account}</Cell>
                                    <Cell label="State">{operation.state}</Cell>
                                    <Cell label="When"><Moment at={operation.createdAt} /></Cell>
                                </tr>
                            ))}
                        </Ledger>
                    )}
                    {operations.data !== undefined && operations.data.length === 0 && (
                        <p className="text-ink-mute">No driver operations have run.</p>
                    )}
                </Section>
            </div>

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
        </Dialog>
    );
}
