import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {instancesQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Cell, Ledger} from "@/ui/ledger";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Callout, Empty} from "@/ui/notice";
import {Section} from "@/ui/page";
import {createSlug} from "@/ui/slug";
import {useToast} from "@/ui/toast";

import {IdentityFields} from "./identity-fields";

type Intent =
    | {readonly kind: "create"}
    | {readonly kind: "edit" | "archive"; readonly environment: Environment};

export function EnvironmentPanel(): ReactElement {
    const {id, environments, archived, can} = useWorkspace();
    const [intent, setDialogIntent] = useState<Intent>();
    const client = useQueryClient();
    const announce = useToast();
    const manageable: boolean = can("environment.manage");

    const restoration = useMutation({
        mutationFn: (environmentId: string) => unwrap(api.PATCH(
            "/workspaces/{workspaceId}/environments/{environmentId}",
            {params: {path: {workspaceId: id, environmentId}}, body: {archived: false}},
        )),
        onSuccess: environment => announce(`${environment.name} restored`),
        onError: error => announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "environment"]}),
    });

    const create: ReactElement | false = manageable && (
        <Button tone="primary" icon="add" onClick={() => setDialogIntent({kind: "create"})}>New environment</Button>
    );

    function close(): void {
        setDialogIntent(undefined);
    }

    return (
        <>
            {environments.length === 0
                ? (
                    <Empty title="No environments" action={create}>
                        An environment is somewhere applications run, such as Production or Staging. Configuration can
                        differ in each one, and every deployment goes to exactly one.
                    </Empty>
                )
                : (
                    <Section title="In use" actions={create} note="Every deployment goes to exactly one environment.">
                        <Ledger label="Environments" columns={["Name", "Slug", "Created", ""]}>
                            {environments.map(environment => (
                                <tr key={environment.id}>
                                    <Cell><span className="font-medium">{environment.name}</span></Cell>
                                    <Cell label="Slug"><code className="font-mono text-code">{environment.slug}</code></Cell>
                                    <Cell label="Created"><Moment at={environment.createdAt} /></Cell>
                                    <Cell>
                                        {manageable && (
                                            <Menu
                                                trigger={(
                                                    <Button
                                                        small
                                                        tone="quiet"
                                                        icon="more"
                                                        aria-label={`Actions for ${environment.name}`}
                                                    />
                                                )}
                                            >
                                                <Item onSelect={() => setDialogIntent({kind: "edit", environment})}>
                                                    Rename
                                                </Item>
                                                <Item
                                                    danger
                                                    onSelect={() => setDialogIntent({kind: "archive", environment})}
                                                >
                                                    Archive
                                                </Item>
                                            </Menu>
                                        )}
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
                    </Section>
                )}
            {archived.length > 0 && (
                <Section title="Archived">
                    <Ledger label="Archived environments" columns={["Name", "Slug", "Archived", ""]}>
                        {archived.map(environment => (
                            <tr key={environment.id}>
                                <Cell>{environment.name}</Cell>
                                <Cell label="Slug"><code className="font-mono text-code">{environment.slug}</code></Cell>
                                <Cell label="Archived">
                                    {environment.archivedAt !== undefined && <Moment at={environment.archivedAt} />}
                                </Cell>
                                <Cell>
                                    {manageable && (
                                        <Button
                                            small
                                            tone="quiet"
                                            disabled={restoration.isPending}
                                            onClick={() => restoration.mutate(environment.id)}
                                        >
                                            Restore
                                        </Button>
                                    )}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                </Section>
            )}
            {intent?.kind === "create" && <EditDialog environment={undefined} onClose={close} />}
            {intent?.kind === "edit" && <EditDialog environment={intent.environment} onClose={close} />}
            {intent?.kind === "archive" && <ArchiveDialog environment={intent.environment} onClose={close} />}
        </>
    );
}

interface EditProps {
    /** Undefined creates one. */
    readonly environment: Environment | undefined;
    readonly onClose: () => void;
}

function EditDialog({environment, onClose}: EditProps): ReactElement {
    const {id} = useWorkspace();
    const [name, setEnvironmentName] = useState(environment?.name ?? "");
    const [slug, setEnvironmentSlug] = useState(environment?.slug);
    const address: string = slug ?? createSlug(name);
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => {
            const body = {name: name.trim(), slug: address};

            return environment === undefined
                ? unwrap(api.POST("/workspaces/{workspaceId}/environments", {params: {path: {workspaceId: id}}, body}))
                : unwrap(api.PATCH("/workspaces/{workspaceId}/environments/{environmentId}", {
                    params: {path: {workspaceId: id, environmentId: environment.id}},
                    body,
                }));
        },
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "environment"]});

            onClose();
        },
    });

    return (
        <Dialog
            open
            title={environment === undefined ? "New environment" : `Rename ${environment.name}`}
            onClose={onClose}
        >
            <Form
                action={environment === undefined ? "Create environment" : "Rename"}
                busy={mutation.isPending}
                blocked={name.trim() === "" || address === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <IdentityFields name={name} slug={address} onName={setEnvironmentName} onSlug={setEnvironmentSlug} />
            </Form>
        </Dialog>
    );
}

interface ArchiveProps {
    readonly environment: Environment;
    readonly onClose: () => void;
}

function ArchiveDialog({environment, onClose}: ArchiveProps): ReactElement {
    const {id} = useWorkspace();
    const {data = []} = useQuery(instancesQuery(id, {environmentId: environment.id}));
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PATCH("/workspaces/{workspaceId}/environments/{environmentId}", {
            params: {path: {workspaceId: id, environmentId: environment.id}},
            body: {archived: true},
        })),
        onSuccess: async () => {
            announce(`${environment.name} archived`);

            onClose();

            await client.invalidateQueries({queryKey: [id, "environment"]});
        },
    });

    return (
        <Dialog open title={`Archive ${environment.name}?`} onClose={onClose}>
            <Form
                action="Archive"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    It disappears from the environment tabs, and nothing more can be deployed to it. You can restore it.
                </p>
                {data.length > 0 && (
                    <Callout tone="warning">
                        {data.length === 1
                            ? "1 instance still belongs"
                            : `${data.length} instances still belong`} to it.
                    </Callout>
                )}
            </Form>
        </Dialog>
    );
}
