import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {registriesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {checkHost, normaliseHost} from "./registry-host";

type Registry = Schema<"Registry">;

type Intent =
    | {readonly kind: "create"}
    | {readonly kind: "replace" | "delete"; readonly registry: Registry};

export function RegistryPanel(): ReactElement {
    const {id, can} = useWorkspace();
    const {data, error, refetch} = useQuery(registriesQuery(id));
    const [intent, setDialogIntent] = useState<Intent>();
    const writable: boolean = can("secret.write");
    const registries: readonly Registry[] = data?.items ?? [];

    const create: ReactElement | false = writable && (
        <Button tone="primary" icon="add" onClick={() => setDialogIntent({kind: "create"})}>Add registry</Button>
    );

    function close(): void {
        setDialogIntent(undefined);
    }

    if (error !== null && data === undefined) {
        return <Failure error={error} subject="image registries" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending />;
    }

    return (
        <>
            {registries.length === 0 && (
                <Empty title="No image registries" action={create}>
                    Public images need nothing here. Add a registry to run images that require signing in.
                </Empty>
            )}
            {registries.length > 0 && (
                <Section
                    title="Image registries"
                    note="Agents sign in with these when they pull an image whose reference begins with the host."
                    actions={create}
                >
                    <Ledger label="Image registries" columns={["Host", "User name", "Credentials changed", ""]}>
                        {registries.map(registry => (
                            <tr key={registry.host}>
                                <Cell>
                                    <span className="font-mono text-code font-semibold break-all">{registry.host}</span>
                                    {registry.host === "docker.io" && (
                                        <span className="block text-note text-ink-mute">Docker Hub</span>
                                    )}
                                </Cell>
                                <Cell label="User name"><span className="break-all">{registry.username}</span></Cell>
                                <Cell label="Credentials changed"><Moment at={registry.updatedAt} /></Cell>
                                <Cell>
                                    {writable && (
                                        <Menu
                                            trigger={(
                                                <Button
                                                    small
                                                    tone="quiet"
                                                    icon="more"
                                                    aria-label={`Actions for ${registry.host}`}
                                                />
                                            )}
                                        >
                                            <Item
                                                icon="secret"
                                                onSelect={() => setDialogIntent({kind: "replace", registry})}
                                            >
                                                Replace credentials
                                            </Item>
                                            <Item
                                                danger
                                                icon="remove"
                                                onSelect={() => setDialogIntent({kind: "delete", registry})}
                                            >
                                                Delete
                                            </Item>
                                        </Menu>
                                    )}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                </Section>
            )}
            {intent?.kind === "create" && (
                <CredentialDialog registry={undefined} known={registries.map(({host}) => host)} onClose={close} />
            )}
            {intent?.kind === "replace" && <CredentialDialog registry={intent.registry} known={[]} onClose={close} />}
            {intent?.kind === "delete" && <DeleteDialog registry={intent.registry} onClose={close} />}
        </>
    );
}

interface CredentialProps {
    /** Undefined adds one. */
    readonly registry: Registry | undefined;
    readonly known: readonly string[];
    readonly onClose: () => void;
}

function CredentialDialog({registry, known, onClose}: CredentialProps): ReactElement {
    const {id} = useWorkspace();
    const [address, setHostText] = useState(registry?.host ?? "");
    const [username, setUserName] = useState(registry?.username ?? "");
    const [password, setPasswordText] = useState("");
    const client = useQueryClient();
    const announce = useToast();
    const host: string = normaliseHost(address);

    // Adding a host again would silently replace credentials that something may be using.
    const problem: string | undefined = known.includes(host)
        ? `${host} is already listed. Replace its credentials from its actions menu.`
        : checkHost(host);

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT("/workspaces/{workspaceId}/registries/{host}", {
            params: {path: {workspaceId: id, host}},
            body: {username: username.trim(), password},
        })),
        // Nothing keeps the password after the dialog has closed.
        gcTime: 0,
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "registry"]});

            announce(registry === undefined ? `${host} added` : `Credentials for ${host} replaced`);

            onClose();
        },
    });

    return (
        <Dialog
            open
            title={registry === undefined ? "Add image registry" : `Replace the credentials for ${registry.host}`}
            onClose={onClose}
        >
            <Form
                action={registry === undefined ? "Add registry" : "Replace credentials"}
                busy={mutation.isPending}
                blocked={problem !== undefined || username.trim() === "" || password === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {registry === undefined && (
                    <Field
                        label="Host"
                        hint="The part of the image reference before the first slash. Use docker.io for Docker Hub."
                        error={address.trim() === "" ? undefined : problem}
                    >
                        {links => (
                            <Input
                                {...links}
                                code
                                autoFocus
                                autoCapitalize="none"
                                placeholder="ghcr.io"
                                value={address}
                                onChange={event => setHostText(event.target.value)}
                            />
                        )}
                    </Field>
                )}
                {registry !== undefined && (
                    <p>
                        The next deployment, start, or restart that pulls an image from this registry uses the new
                        credentials. Instances that are already running are not affected.
                    </p>
                )}
                <Field label="User name">
                    {links => (
                        <Input
                            {...links}
                            autoCapitalize="none"
                            maxLength={255}
                            value={username}
                            onChange={event => setUserName(event.target.value)}
                        />
                    )}
                </Field>
                <Field
                    label="Password or access token"
                    hint="Stored encrypted and never shown again. A token that can only read images is enough."
                >
                    {links => (
                        <Input
                            {...links}
                            type="password"
                            autoComplete="new-password"
                            maxLength={16384}
                            value={password}
                            onChange={event => setPasswordText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface DeleteProps {
    readonly registry: Registry;
    readonly onClose: () => void;
}

function DeleteDialog({registry: {host}, onClose}: DeleteProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/registries/{host}", {
            params: {path: {workspaceId: id, host}},
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "registry"]});

            announce(`${host} deleted`);

            onClose();
        },
    });

    return (
        <Dialog open title={`Delete ${host}?`} onClose={onClose}>
            <Form
                action="Delete registry"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Runtime forgets the credentials. Running instances continue, but a deployment, start, or restart
                    fails if it has to pull a private image from this registry.
                </p>
            </Form>
        </Dialog>
    );
}
