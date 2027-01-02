import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {useToast} from "@/ui/toast";

import type {Datastore} from "./datastore-queries";

export function CreateDialog({onClose}: {readonly onClose: () => void}): ReactElement {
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
        <Dialog open title="Add a database" onClose={onClose}>
            <Form
                action="Add database"
                busy={mutation.isPending}
                blocked={storeName.trim() === "" || engine.trim() === "" || scopeId === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Belongs to" hint="Applications here and beneath it may use it.">
                    {links => (
                        <Select {...links} value={scopeId} onChange={event => setScopeId(event.target.value)}>
                            <option value="" disabled>Choose a place</option>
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

export function DeleteDialog(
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
                action="Delete database"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Runtime forgets this entry and its outputs. The database itself is not touched. Deletion is refused
                    while an application still uses an output.
                </p>
            </Form>
        </Dialog>
    );
}
