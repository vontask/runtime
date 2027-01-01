import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, collect, PAGE_SIZE, settle, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {describePath} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

type Datastore = Schema<"Datastore">;
type DatastoreOutput = Schema<"DatastoreOutput">;
type OperationAction = NonNullable<Schema<"DatastoreOperationCreate">["action"]>;

const limit = PAGE_SIZE;

function datastoresQuery(workspaceId: string) {
    return {
        queryKey: [workspaceId, "datastore"] as const,
        queryFn: ({signal}: {signal: AbortSignal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/datastores",
            {signal, params: {path: {workspaceId}, query: {limit, cursor}}},
        ))),
    };
}

function outputsQuery(workspaceId: string, datastoreId: string) {
    return {
        queryKey: [workspaceId, "datastore", datastoreId, "outputs"] as const,
        queryFn: ({signal}: {signal: AbortSignal}) => unwrap(api.GET(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/outputs",
            {signal, params: {path: {workspaceId, datastoreId}}},
        )).then(result => result.items),
    };
}

function bindingsQuery(workspaceId: string, datastoreId: string) {
    return {
        queryKey: [workspaceId, "datastore", datastoreId, "bindings"] as const,
        queryFn: ({signal}: {signal: AbortSignal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/bindings",
            {signal, params: {path: {workspaceId, datastoreId}, query: {limit, cursor}}},
        ))),
    };
}

function operationsQuery(workspaceId: string, datastoreId: string) {
    return {
        queryKey: [workspaceId, "datastore", datastoreId, "operations"] as const,
        queryFn: ({signal}: {signal: AbortSignal}) => collect(cursor => unwrap(api.GET(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/operations",
            {signal, params: {path: {workspaceId, datastoreId}, query: {limit, cursor}}},
        ))),
    };
}

type Intent =
    | {readonly kind: "create"}
    | {readonly kind: "open"; readonly datastore: Datastore}
    | {readonly kind: "delete"; readonly datastore: Datastore};

export function DatastoresPage(): ReactElement {
    const {id, can} = useWorkspace();
    const {data, error, refetch} = useQuery(datastoresQuery(id));
    const [intent, setIntent] = useState<Intent>();
    const writable: boolean = can("datastore.create");
    const items: readonly Datastore[] = data ?? [];

    const create: ReactElement | false = writable && (
        <Button tone="primary" icon="add" onClick={() => setIntent({kind: "create"})}>Add datastore</Button>
    );

    return (
        <Page
            title="Datastores"
            summary="Databases and other stores applications use. Register any engine, name its outputs, and bind them."
            actions={items.length > 0 && create}
        >
            {error !== null && <Failure error={error} subject="datastores" retry={refetch} />}
            {data === undefined && error === null && <Pending />}
            {data !== undefined && items.length === 0 && (
                <Empty title="No datastores" action={create}>
                    Register a datastore that already exists to record its endpoint and outputs. Runtime never has to
                    provision or host it.
                </Empty>
            )}
            {items.length > 0 && (
                <Ledger label="Datastores" columns={["Name", "Engine", "Endpoint", "Driver", "Owner", "Created", ""]}>
                    {items.map(datastore => (
                        <tr key={datastore.id}>
                            <Cell>
                                <button
                                    type="button"
                                    onClick={() => setIntent({kind: "open", datastore})}
                                    className="font-mono text-code font-semibold break-all decoration-edge underline-offset-3 hover:underline"
                                >
                                    {datastore.name}
                                </button>
                            </Cell>
                            <Cell label="Engine">{datastore.engine}</Cell>
                            <Cell label="Endpoint">
                                <span className="font-mono text-code break-all">
                                    {datastore.endpoint.host ?? ""}
                                    {datastore.endpoint.port !== undefined && `:${datastore.endpoint.port}`}
                                    {datastore.endpoint.database !== undefined && `/${datastore.endpoint.database}`}
                                </span>
                            </Cell>
                            <Cell label="Driver">{datastore.driver}</Cell>
                            <Cell label="Owner">{datastore.ownerName}</Cell>
                            <Cell label="Created"><Moment at={datastore.createdAt} /></Cell>
                            <Cell>
                                <Menu trigger={
                                    <Button tone="quiet" icon="more" aria-label={`Actions for ${datastore.name}`} />
                                }>
                                    <Item icon="right" onSelect={() => setIntent({kind: "open", datastore})}>Open</Item>
                                    {can("datastore.destroy", {scopeId: datastore.scopeId}) && (
                                        <Item
                                            icon="remove"
                                            danger
                                            onSelect={() => setIntent({kind: "delete", datastore})}
                                        >
                                            Delete datastore
                                        </Item>
                                    )}
                                </Menu>
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            {intent?.kind === "create" && <CreateDialog onClose={() => setIntent(undefined)} />}
            {intent?.kind === "delete" && (
                <DeleteDialog datastore={intent.datastore} onClose={() => setIntent(undefined)} />
            )}
            {intent?.kind === "open" && (
                <DetailDialog datastore={intent.datastore} onClose={() => setIntent(undefined)} />
            )}
        </Page>
    );
}

function CreateDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const {id, name, tree, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const scopes = [...tree.nodes.values()].filter(({scope}) => can("datastore.create", {scopeId: scope.id}));
    const [scopeId, setScopeId] = useState<string>(tree.root?.scope.id ?? "");
    const [storeName, setName] = useState("");
    const [engine, setEngine] = useState("postgres");
    const [host, setHost] = useState("");
    const [port, setPort] = useState("");
    const [database, setDatabase] = useState("");
    const [driver, setDriver] = useState("external");
    const [description, setDescription] = useState("");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/datastores", {
            params: {path: {workspaceId: id}},
            body: {
                scopeId,
                name: storeName.trim(),
                engine: engine.trim(),
                description,
                driver: driver.trim() === "" ? undefined : driver.trim(),
                endpoint: {
                    host: host.trim() === "" ? undefined : host.trim(),
                    port: port.trim() === "" ? undefined : Number(port),
                    database: database.trim() === "" ? undefined : database.trim(),
                },
            },
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "datastore"]});
            announce(`${storeName} registered`);
            onClose();
        },
    });

    return (
        <Dialog open title="Register a datastore" onClose={onClose}>
            <Form
                action="Add datastore"
                busy={mutation.isPending}
                blocked={storeName.trim() === "" || engine.trim() === "" || scopeId === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Belongs to" hint="Applications in this scope and beneath it may use it.">
                    {links => (
                        <Select {...links} value={scopeId} onChange={event => setScopeId(event.target.value)}>
                            <option value="" disabled>Choose a scope</option>
                            {scopes.map(node => (
                                <option key={node.scope.id} value={node.scope.id}>{describePath(node, name)}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Name">
                    {links => (
                        <Input {...links} autoFocus value={storeName} onChange={event => setName(event.target.value)} />
                    )}
                </Field>
                <Field label="Engine" hint="Any name, such as postgres, mariadb, mongodb, or redis.">
                    {links => (
                        <Input {...links} code value={engine} onChange={event => setEngine(event.target.value)} />
                    )}
                </Field>
                <Field label="Host">
                    {links => <Input {...links} code value={host} onChange={event => setHost(event.target.value)} />}
                </Field>
                <div className="grid grid-cols-2 gap-3">
                    <Field label="Port">
                        {links => (
                            <Input
                                {...links}
                                code
                                inputMode="numeric"
                                value={port}
                                onChange={event => setPort(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Database">
                        {links => (
                            <Input
                                {...links}
                                code
                                value={database}
                                onChange={event => setDatabase(event.target.value)}
                            />
                        )}
                    </Field>
                </div>
                <Field label="Driver" hint="external records it by hand; fake exercises driver operations in tests.">
                    {links => (
                        <Input {...links} code value={driver} onChange={event => setDriver(event.target.value)} />
                    )}
                </Field>
                <Field label="Description">
                    {links => (
                        <Input {...links} value={description} onChange={event => setDescription(event.target.value)} />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function DeleteDialog(
    {datastore, onClose}: {readonly datastore: Datastore; readonly onClose: () => void},
): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/datastores/{datastoreId}", {
            params: {path: {workspaceId: id, datastoreId: datastore.id}},
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "datastore"]});
            announce(`${datastore.name} removed`);
            onClose();
        },
    });

    return (
        <Dialog open title={`Delete ${datastore.name}?`} onClose={onClose}>
            <Form
                action="Delete datastore"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Runtime forgets the registry entry and its outputs. Removal is refused while any binding still uses
                    it, and the database itself is not touched.
                </p>
            </Form>
        </Dialog>
    );
}

type DetailIntent =
    | {readonly kind: "output"; readonly output?: DatastoreOutput}
    | {readonly kind: "rotate"; readonly output: DatastoreOutput}
    | {readonly kind: "bind"}
    | {readonly kind: "operate"};

function DetailDialog(
    {datastore, onClose}: {readonly datastore: Datastore; readonly onClose: () => void},
): ReactElement {
    const {id, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const outputs = useQuery(outputsQuery(id, datastore.id));
    const bindings = useQuery(bindingsQuery(id, datastore.id));
    const operations = useQuery(operationsQuery(id, datastore.id));
    const [intent, setIntent] = useState<DetailIntent>();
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
            announce("Binding removed");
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
                    note="Secret outputs are encrypted and reach applications as exact secret versions."
                    actions={writable && (
                        <Button small icon="add" onClick={() => setIntent({kind: "output"})}>Add output</Button>
                    )}
                >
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
                    title="Bindings"
                    note="Each binding pins the output versions it was created with."
                    actions={writable && (
                        <Button small icon="add" onClick={() => setIntent({kind: "bind"})}>Bind outputs</Button>
                    )}
                >
                    {bindings.data !== undefined && bindings.data.length === 0 && (
                        <p className="text-ink-mute">Nothing uses this datastore yet.</p>
                    )}
                    {bindings.data !== undefined && bindings.data.length > 0 && (
                        <Ledger label="Bindings" columns={["Scope", "Environment", "Items", ""]}>
                            {bindings.data.map(binding => (
                                <tr key={binding.id}>
                                    <Cell><ScopeLink scopeId={binding.scopeId} /></Cell>
                                    <Cell label="Environment">
                                        {binding.environmentId === undefined ? "Every environment" : "One environment"}
                                    </Cell>
                                    <Cell label="Items">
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
                                        <Button
                                            tone="quiet"
                                            icon="remove"
                                            aria-label="Remove binding"
                                            busy={unbind.isPending}
                                            onClick={() => unbind.mutate(binding.id)}
                                        />
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
                    )}
                </Section>

                <Section
                    title="Driver operations"
                    note="Database and account work is optional. The fake driver only records what it would do."
                    actions={writable && (
                        <Button small icon="start" onClick={() => setIntent({kind: "operate"})}>Run operation</Button>
                    )}
                >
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

function OutputDialog(
    {datastoreId, output, onClose}:
        {readonly datastoreId: string; readonly output?: DatastoreOutput; readonly onClose: () => void},
): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [name, setName] = useState(output?.name ?? "");
    const [secret, setSecret] = useState(output?.secret ?? true);
    const [value, setValue] = useState("");
    const [description, setDescription] = useState(output?.description ?? "");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/outputs/{outputName}",
            {
                params: {path: {workspaceId: id, datastoreId, outputName: output?.name ?? name.trim()}},
                body: {secret, value, description},
            },
        )),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "datastore", datastoreId]});
            announce(`${output?.name ?? name} saved`);
            onClose();
        },
    });

    return (
        <Dialog open title={output === undefined ? "Add output" : `Replace ${output.name}`} onClose={onClose}>
            <Form
                action={output === undefined ? "Add output" : "Save value"}
                busy={mutation.isPending}
                blocked={value === "" || (output === undefined && name.trim() === "")}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {output === undefined && (
                    <Field label="Name" hint="Lowercase letters, digits, and hyphens.">
                        {links => (
                            <Input
                                {...links}
                                code
                                autoFocus
                                value={name}
                                onChange={event => setName(event.target.value)}
                            />
                        )}
                    </Field>
                )}
                <Checkbox
                    label="Secret"
                    note="Encrypted as a workspace secret with an immutable version."
                    checked={secret}
                    disabled={output !== undefined}
                    onChange={setSecret}
                />
                <Field label="Value">
                    {links => (
                        <Input
                            {...links}
                            code
                            type={secret ? "password" : "text"}
                            value={value}
                            onChange={event => setValue(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Description">
                    {links => (
                        <Input {...links} value={description} onChange={event => setDescription(event.target.value)} />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function RotateDialog(
    {datastoreId, output, onClose}:
        {readonly datastoreId: string; readonly output: DatastoreOutput; readonly onClose: () => void},
): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [value, setValue] = useState("");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST(
            "/workspaces/{workspaceId}/datastores/{datastoreId}/outputs/{outputName}/rotate",
            {
                params: {path: {workspaceId: id, datastoreId, outputName: output.name}},
                body: {value},
            },
        )),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "datastore", datastoreId]});
            announce(`${output.name} rotated; existing bindings keep version ${output.latestVersion}`);
            onClose();
        },
    });

    return (
        <Dialog open title={`Rotate ${output.name}`} onClose={onClose}>
            <Form
                action="Rotate"
                busy={mutation.isPending}
                blocked={value.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    A new version is added. Bindings keep the version they pinned, so the earlier value stays usable
                    until each binding is updated.
                </p>
                <Field label="New value">
                    {links => (
                        <Input
                            {...links}
                            code
                            type={output.secret ? "password" : "text"}
                            value={value}
                            onChange={event => setValue(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function BindDialog(
    {datastoreId, outputs, onClose}:
        {readonly datastoreId: string; readonly outputs: readonly DatastoreOutput[]; readonly onClose: () => void},
): ReactElement {
    const {id, name, tree, environments, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const scopes = [...tree.nodes.values()].filter(({scope}) => can("config.write", {scopeId: scope.id}));
    const [scopeId, setScopeId] = useState(tree.root?.scope.id ?? "");
    const [envId, setEnvId] = useState("");
    const [outputName, setOutputName] = useState(outputs[0]?.name ?? "");
    const [kind, setKind] = useState<"variable" | "file">("variable");
    const [path, setPath] = useState("");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/datastores/{datastoreId}/bindings", {
            params: {path: {workspaceId: id, datastoreId}},
            body: {
                scopeId,
                environmentId: envId === "" ? undefined : envId,
                items: [{output: outputName, kind, path: path.trim()}],
            },
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "datastore", datastoreId]});
            announce("Binding added");
            onClose();
        },
    });

    return (
        <Dialog open title="Bind outputs" onClose={onClose}>
            <Form
                action="Bind"
                busy={mutation.isPending}
                blocked={scopeId === "" || outputName === "" || path.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    One output per binding from this form. Create another binding per output; the CLI accepts several
                    items at once.
                </p>
                <Field label="At scope" hint="Applies here and to everything inside.">
                    {links => (
                        <Select {...links} value={scopeId} onChange={event => setScopeId(event.target.value)}>
                            <option value="" disabled>Choose a scope</option>
                            {scopes.map(node => (
                                <option key={node.scope.id} value={node.scope.id}>{describePath(node, name)}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Environment" hint="Leave empty for every environment.">
                    {links => (
                        <Select {...links} value={envId} onChange={event => setEnvId(event.target.value)}>
                            <option value="">Every environment</option>
                            {environments.map(environment => (
                                <option key={environment.id} value={environment.id}>{environment.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Output">
                    {links => (
                        <Select {...links} value={outputName} onChange={event => setOutputName(event.target.value)}>
                            {outputs.map(output => (
                                <option key={output.name} value={output.name}>{output.name}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Kind">
                    {links => (
                        <Select
                            {...links}
                            value={kind}
                            onChange={event => setKind(event.target.value as "variable" | "file")}
                        >
                            <option value="variable">Variable</option>
                            <option value="file">File (template)</option>
                        </Select>
                    )}
                </Field>
                <Field
                    label={kind === "variable" ? "Variable name" : "File path"}
                    hint={kind === "variable" ? "For example db.password." : "Relative to the application's files."}
                >
                    {links => (
                        <Input {...links} code value={path} onChange={event => setPath(event.target.value)} />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

function OperateDialog(
    {datastoreId, onClose}: {readonly datastoreId: string; readonly onClose: () => void},
): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [action, setAction] = useState<OperationAction>("create");
    const [databaseName, setDatabaseName] = useState("");
    const [account, setAccount] = useState("");
    const [password, setPassword] = useState("");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/datastores/{datastoreId}/operations", {
            params: {path: {workspaceId: id, datastoreId}},
            body: {
                action,
                database: databaseName.trim() === "" ? undefined : databaseName.trim(),
                account: account.trim() === "" ? undefined : account.trim(),
                password: action === "rotate_credential" && password !== "" ? password : undefined,
            },
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "datastore", datastoreId]});
            announce(`${action} recorded`);
            onClose();
        },
    });

    return (
        <Dialog open title="Run driver operation" onClose={onClose}>
            <Form
                action="Run"
                busy={mutation.isPending}
                blocked={databaseName.trim() === "" ||
                    (action === "rotate_credential" && password === "") ||
                    ((action === "rotate_credential" || action === "retire_credential") && account.trim() === "")}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Action">
                    {links => (
                        <Select
                            {...links}
                            value={action}
                            onChange={event => setAction(event.target.value as OperationAction)}
                        >
                            <option value="create">Create database and account</option>
                            <option value="adopt">Adopt existing database</option>
                            <option value="archive">Archive database</option>
                            <option value="remove">Remove database and account</option>
                            <option value="rotate_credential">Rotate credential</option>
                            <option value="retire_credential">Retire previous credential</option>
                        </Select>
                    )}
                </Field>
                <Field label="Database">
                    {links => (
                        <Input
                            {...links}
                            code
                            autoFocus
                            value={databaseName}
                            onChange={event => setDatabaseName(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Account" hint="Required for credential actions.">
                    {links => (
                        <Input {...links} code value={account} onChange={event => setAccount(event.target.value)} />
                    )}
                </Field>
                {action === "rotate_credential" && (
                    <Field label="New password" hint="Sent to the driver only and never stored or shown again.">
                        {links => (
                            <Input
                                {...links}
                                code
                                type="password"
                                value={password}
                                onChange={event => setPassword(event.target.value)}
                            />
                        )}
                    </Field>
                )}
            </Form>
        </Dialog>
    );
}
