import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Permission} from "@/api/access";
import {api, type Schema, unwrap} from "@/api/client";
import {panelConnectionsQuery, panelImportsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

type PanelConnection = Schema<"PanelConnection">;
type PanelImport = Schema<"PanelImport">;

function stateTone(state: PanelImport["state"]): "settled" | "moving" | "failed" {
    switch (state) {
        case "succeeded":
            return "settled";
        case "failed":
            return "failed";
        default:
            return "moving";
    }
}

/** Names only the counts that are not zero. */
function describeTotals({total, planned, applied, skipped, unsupported, failed}: PanelImport): string {
    const counts: string = [
        [planned, "to create"],
        [applied, "created"],
        [skipped, "skipped"],
        [unsupported, "not supported"],
        [failed, "failed"],
    ].filter(([count]) => count !== 0).map(([count, text]) => `${count} ${text}`).join(", ");

    return counts === "" ? `${total} items` : counts;
}

export function PanelsPage(): ReactElement {
    const {id, slug, name, tree, environments, holds, can} = useWorkspace();
    const connections = useQuery({...panelConnectionsQuery(id), enabled: holds("workspace.manage")});
    const imports = useQuery({...panelImportsQuery(id), enabled: holds("config.read")});
    const [addingConnection, setAddingConnection] = useState(false);
    const [planningImport, setPlanningImport] = useState(false);
    const [removing, setRemoving] = useState<PanelConnection>();
    const client = useQueryClient();
    const announce = useToast();

    const needed: readonly Permission[] = [
        "scope.manage", "config.write", "target.write", "release.create", "secret.write",
    ];

    const mayImport: boolean = needed.every(permission => holds(permission));

    const remove = useMutation({
        mutationFn: (connectionId: string) => unwrap(api.DELETE(
            "/workspaces/{workspaceId}/panel-connections/{connectionId}",
            {params: {path: {workspaceId: id, connectionId}}},
        )),
        onSuccess: () => {
            announce("Panel connection removed.");
            setRemoving(undefined);
            void client.invalidateQueries({queryKey: [id, "panel_connection"]});
            void client.invalidateQueries({queryKey: [id, "panel_import"]});
        },
    });

    const items = connections.data?.items ?? [];
    const plans = imports.data ?? [];

    const scopes = tree.root === undefined ? [] : [
        tree.root,
        ...Array.from(tree.nodes.values()).filter(node => node.scope.kind === "group"
            && can("scope.manage", {scopeId: node.scope.id})),
    ];

    return (
        <Page
            title="Panel imports"
            summary="Bring servers over from Pterodactyl or Pelican. The panel is only read."
            actions={(
                <>
                    {holds("workspace.manage") && (
                        <Button onClick={() => setAddingConnection(true)}>Add connection</Button>
                    )}
                    {mayImport && items.length > 0 && (
                        <Button tone="primary" icon="add" onClick={() => setPlanningImport(true)}>
                            Preview an import
                        </Button>
                    )}
                </>
            )}
        >
            {holds("workspace.manage") && (
                <Section
                    title="Connections"
                    note="Keys are stored encrypted and never shown again."
                >
                    {connections.error !== null && connections.data === undefined && (
                        <Failure error={connections.error} subject="panel connections" retry={connections.refetch} />
                    )}
                    {connections.data === undefined && connections.error === null && <Pending />}
                    {connections.data !== undefined && items.length === 0 && (
                        <Empty title="No panel connections" action={
                            <Button tone="primary" onClick={() => setAddingConnection(true)}>Add connection</Button>
                        }>
                            Connect a Pterodactyl or Pelican panel to read its nodes, eggs, and servers.
                        </Empty>
                    )}
                    {items.length > 0 && (
                        <Ledger
                            label="Panel connections"
                            columns={["Name", "Product", "Address", "Keys", "Verified", ""]}
                        >
                            {items.map(connection => (
                                <tr key={connection.id}>
                                    <Cell>{connection.name}</Cell>
                                    <Cell label="Product"><span className="capitalize">{connection.product}</span></Cell>
                                    <Cell label="Address">
                                        <span className="font-mono text-code break-all">{connection.address}</span>
                                    </Cell>
                                    <Cell label="Keys">
                                        {connection.hasApplicationKey ? "Application" : "None"}
                                        {connection.hasClientKey ? " and client" : ""}
                                    </Cell>
                                    <Cell label="Verified">
                                        {connection.verifiedAt === undefined
                                            ? <span className="text-ink-mute">Not yet</span>
                                            : <Moment at={connection.verifiedAt} />}
                                    </Cell>
                                    <Cell>
                                        <Menu
                                            trigger={(
                                                <Button
                                                    small
                                                    tone="quiet"
                                                    icon="more"
                                                    aria-label={`Actions for ${connection.name}`}
                                                />
                                            )}
                                        >
                                            <Item danger onSelect={() => setRemoving(connection)}>Remove</Item>
                                        </Menu>
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
                    )}
                </Section>
            )}

            <Section
                title="Imports"
                note="A preview lists what would be created and changes nothing."
            >
                {imports.error !== null && imports.data === undefined && (
                    <Failure error={imports.error} subject="panel imports" retry={imports.refetch} />
                )}
                {imports.data === undefined && imports.error === null && <Pending />}
                {imports.data !== undefined && plans.length === 0 && (
                    <Empty title="No imports yet">
                        {items.length === 0
                            ? "Add a panel connection first, then preview an import."
                            : "Preview an import to see what it would create."}
                    </Empty>
                )}
                {plans.length > 0 && (
                    <Ledger
                        label="Panel imports"
                        columns={["Import", "State", "Kind", "Runs with", "Totals"]}
                    >
                        {plans.map(plan => (
                            <tr key={plan.id}>
                                <Cell>
                                    <Link
                                        to="/$workspace/panels/$importId"
                                        params={{workspace: slug, importId: plan.id}}
                                        className="font-medium decoration-edge underline-offset-3 hover:underline"
                                    >
                                        <Moment at={plan.createdAt} />
                                    </Link>
                                </Cell>
                                <Cell label="State">
                                    <Status tone={stateTone(plan.state)}>
                                        <span className="capitalize">{plan.state}</span>
                                    </Status>
                                </Cell>
                                <Cell label="Kind">{plan.dryRun ? "Preview" : "Import"}</Cell>
                                <Cell label="Runs with"><span className="capitalize">{plan.provider}</span></Cell>
                                <Cell label="Totals">
                                    <span className="text-ink-soft">{describeTotals(plan)}</span>
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
            </Section>

            {addingConnection && (
                <ConnectionDialog onClose={() => setAddingConnection(false)} />
            )}
            {removing !== undefined && (
                <Dialog open title={`Remove ${removing.name}?`} onClose={() => setRemoving(undefined)}>
                    <Form
                        action="Remove connection"
                        tone="danger"
                        busy={remove.isPending}
                        error={remove.error}
                        onSubmit={() => remove.mutate(removing.id)}
                        onCancel={() => setRemoving(undefined)}
                    >
                        <p>
                            Runtime forgets the address and its keys. The panel itself is not changed, and anything
                            already imported stays.
                        </p>
                    </Form>
                </Dialog>
            )}
            {planningImport && (
                <ImportDialog
                    connections={items}
                    scopes={scopes}
                    environments={environments}
                    workspaceName={name}
                    onClose={() => setPlanningImport(false)}
                />
            )}
        </Page>
    );
}

function ConnectionDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();
    const [name, setName] = useState("");
    const [product, setProduct] = useState<"pterodactyl" | "pelican">("pterodactyl");
    const [address, setAddress] = useState("");
    const [applicationKey, setApplicationKey] = useState("");
    const [clientKey, setClientKey] = useState("");

    const create = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/panel-connections", {
            params: {path: {workspaceId: id}},
            body: {
                name, product, address, applicationKey,
                ...(clientKey === "" ? {} : {clientKey}),
            },
        })),
        onSuccess: connection => {
            announce(`Connection ${connection.name} stored.`);
            void client.invalidateQueries({queryKey: [id, "panel_connection"]});
            onClose();
        },
    });

    return (
        <Dialog
            open
            title="Add a panel connection"
            summary="Requires workspace management and a recent sign-in. Keys are sent once and stored encrypted."
            onClose={onClose}
        >
            <Form
                action="Save connection"
                busy={create.isPending}
                blocked={name.trim() === "" || address.trim() === "" || applicationKey.trim() === ""}
                error={create.error}
                onSubmit={() => create.mutate()}
                onCancel={onClose}
            >
                <Field label="Name">
                    {links => (
                        <Input
                            {...links}
                            value={name}
                            maxLength={100}
                            onChange={event => setName(event.target.value)}
                        />
                    )}
                </Field>
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Product">
                        {links => (
                            <Select
                                {...links}
                                value={product}
                                onChange={event => setProduct(event.target.value as "pterodactyl" | "pelican")}
                            >
                                <option value="pterodactyl">Pterodactyl</option>
                                <option value="pelican">Pelican</option>
                            </Select>
                        )}
                    </Field>
                    <Field label="Address" hint="Base URL without a path, query, or credentials.">
                        {links => (
                            <Input
                                {...links}
                                code
                                value={address}
                                placeholder="https://panel.example.com"
                                onChange={event => setAddress(event.target.value)}
                            />
                        )}
                    </Field>
                </div>
                <Field label="Application API key">
                    {links => (
                        <Input
                            {...links}
                            type="password"
                            code
                            autoComplete="new-password"
                            value={applicationKey}
                            onChange={event => setApplicationKey(event.target.value)}
                        />
                    )}
                </Field>
                <Field
                    label="Client API key (optional)"
                    hint="Adds subusers, schedules, databases, and backup records to the survey."
                >
                    {links => (
                        <Input
                            {...links}
                            type="password"
                            code
                            autoComplete="new-password"
                            value={clientKey}
                            onChange={event => setClientKey(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface ImportDialogProps {
    readonly connections: readonly PanelConnection[];
    readonly scopes: readonly {readonly scope: Schema<"Scope">}[];
    readonly environments: readonly Schema<"Environment">[];
    readonly workspaceName: string;
    readonly onClose: () => void;
}

function ImportDialog({connections, scopes, environments, workspaceName, onClose}: ImportDialogProps): ReactElement {
    const {id, slug} = useWorkspace();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();
    const [connectionId, setConnectionId] = useState(connections[0]?.id ?? "");
    const [scopeId, setScopeId] = useState(scopes[0]?.scope.id ?? "");
    const [environmentId, setEnvironmentId] = useState(environments[0]?.id ?? "");
    const [provider, setProvider] = useState<"docker" | "pterodactyl" | "pelican">("docker");
    const [dryRun, setDryRun] = useState(true);

    const create = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/panel-imports", {
            params: {path: {workspaceId: id}},
            body: {connectionId, scopeId, environmentId, provider, dryRun},
        })),
        onSuccess: async imported => {
            announce(dryRun ? "Preview queued." : "Import queued.");
            await client.invalidateQueries({queryKey: [id, "panel_import"]});
            onClose();

            await navigate({
                to: "/$workspace/panels/$importId",
                params: {workspace: slug, importId: imported.id},
                search: previous => ({env: previous.env}),
            });
        },
    });

    const scopeName = (node: {readonly scope: Schema<"Scope">}): string =>
        node.scope.path === "/" ? `All of ${workspaceName}` : node.scope.path.replace(/^\//, "").replace(/\//g, " / ");

    return (
        <Dialog
            open
            wide
            title="Import from a panel"
            summary="Each panel server becomes an application with one instance in the chosen environment."
            onClose={onClose}
        >
            <Form
                action={dryRun ? "Preview import" : "Import"}
                busy={create.isPending}
                blocked={connectionId === "" || scopeId === "" || environmentId === ""}
                error={create.error}
                onSubmit={() => create.mutate()}
                onCancel={onClose}
            >
                <Field label="Connection">
                    {links => (
                        <Select {...links} value={connectionId} onChange={event => setConnectionId(event.target.value)}>
                            {connections.map(connection => (
                                <option key={connection.id} value={connection.id}>
                                    {connection.name} ({connection.product})
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Create in" hint="Applications are created inside this group.">
                        {links => (
                            <Select {...links} value={scopeId} onChange={event => setScopeId(event.target.value)}>
                                {scopes.map(node => (
                                    <option key={node.scope.id} value={node.scope.id}>{scopeName(node)}</option>
                                ))}
                            </Select>
                        )}
                    </Field>
                    <Field label="Environment">
                        {links => (
                            <Select
                                {...links}
                                value={environmentId}
                                onChange={event => setEnvironmentId(event.target.value)}
                            >
                                {environments.map(environment => (
                                    <option key={environment.id} value={environment.id}>{environment.name}</option>
                                ))}
                            </Select>
                        )}
                    </Field>
                </div>
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Runs with" hint="Used until an instance is given a machine.">
                        {links => (
                            <Select
                                {...links}
                                value={provider}
                                onChange={event => setProvider(event.target.value as typeof provider)}
                            >
                                <option value="docker">Docker</option>
                                <option value="pterodactyl">Pterodactyl</option>
                                <option value="pelican">Pelican</option>
                            </Select>
                        )}
                    </Field>
                    <div className="self-end pb-2">
                        <Checkbox
                            label="Preview only"
                            note="Turn off to import now."
                            checked={dryRun}
                            onChange={setDryRun}
                        />
                    </div>
                </div>
                {!dryRun && (
                    <Callout tone="warning">
                        This creates groups, applications, templates, deployment targets, instances, releases,
                        secrets, and
                        access. It cannot be undone in one step, and needs a recent sign-in.
                    </Callout>
                )}
            </Form>
        </Dialog>
    );
}
