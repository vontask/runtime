import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {useToast} from "@/ui/toast";

import type {DatastoreOutput, OperationAction} from "./datastore-queries";

export function OutputDialog(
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

export function RotateDialog(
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
                    Applications keep the version they were given, so the earlier value must stay valid until each is
                    updated.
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

export function BindDialog(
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
            announce("Access added");
            onClose();
        },
    });

    return (
        <Dialog open title="Give an application access" onClose={onClose}>
            <Form
                action="Add"
                busy={mutation.isPending}
                blocked={scopeId === "" || outputName === "" || path.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    Passes one output to an application as a variable or a file. Repeat this for each output.
                </p>
                <Field label="Application or group" hint="Applies here and to everything inside.">
                    {links => (
                        <Select {...links} value={scopeId} onChange={event => setScopeId(event.target.value)}>
                            <option value="" disabled>Choose one</option>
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

export function OperateDialog(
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
        <Dialog open title="Run a driver operation" onClose={onClose}>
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
