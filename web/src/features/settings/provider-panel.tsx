import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, settle, unwrap, type Schema} from "@/api/client";
import {providersQuery, securityQuery} from "@/api/queries";
import {Renewal} from "@/features/identity/renewal";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {DataTable} from "@/ui/data-table";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input} from "@/ui/field";
import {Item} from "@/ui/menu";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";
import {useToast} from "@/ui/toast";

type Provider = Schema<"IdentityProvider">;

type Action = "enable" | "disable" | "delete";

interface Task {
    readonly action: Action;
    readonly provider: Provider;
}

export function ProviderPanel(): ReactElement {
    const providers = useQuery(providersQuery);
    const security = useQuery(securityQuery);
    const [editing, setEditedProvider] = useState<Provider | "new">();
    const [pending, setPendingTask] = useState<Task>();
    const [added, setAddedProvider] = useState<Provider>();
    const stale: boolean = security.data?.fresh === false;

    const add: ReactElement = (
        <Button tone="primary" icon="add" disabled={stale} onClick={() => setEditedProvider("new")}>
            Add provider
        </Button>
    );

    return (
        <>
            {stale && <Renewal>You signed in a while ago. Sign in again to change identity providers.</Renewal>}
            {providers.error !== null && (
                <Failure error={providers.error} subject="identity providers" retry={providers.refetch} />
            )}
            {providers.data === undefined && providers.error === null && <Pending />}
            {providers.data?.items.length === 0 && (
                <Empty title="No identity providers" action={add}>
                    Add an OpenID Connect provider to let people sign in with the accounts your organisation already
                    manages.
                </Empty>
            )}
            {providers.data !== undefined && providers.data.items.length > 0 && (
                <Section
                    title="For the whole installation"
                    note="Workspace access is still given in each workspace."
                    actions={add}
                >
                    <DataTable
                        label="Identity providers"
                        rows={providers.data.items}
                        identify={provider => provider.id}
                        describe={provider => provider.name}
                        order="provider"
                        columns={[
                            {
                                key: "provider",
                                label: "Provider",
                                sort: provider => provider.name,
                                render: ({name, issuer, clientId, clientSecretSet}) => (
                                    <>
                                        <span className="font-medium break-words">{name}</span>
                                        <span className="block text-note break-all text-ink-mute">
                                            {issuer}, client {clientId},{" "}
                                            {clientSecretSet ? "secret stored" : "no client secret"}
                                        </span>
                                    </>
                                ),
                            },
                            {
                                key: "state",
                                label: "State",
                                sort: provider => provider.enabled ? 0 : 1,
                                render: ({enabled}) => (
                                    <Status tone={enabled ? "settled" : "idle"}>
                                        {enabled ? "Enabled" : "Disabled"}
                                    </Status>
                                ),
                            },
                            {
                                key: "accounts",
                                label: "New people",
                                render: ({provision}) => provision ? "Get an account" : "Must link it first",
                            },
                            {
                                key: "redirect",
                                label: "Redirect address",
                                render: ({name, callbackUrl}) => (
                                    <Snippet value={callbackUrl} label={`Copy the redirect address for ${name}`} />
                                ),
                            },
                        ]}
                        menu={provider => (
                            <>
                                <Item disabled={stale} onSelect={() => setEditedProvider(provider)}>Edit</Item>
                                <Item
                                    disabled={stale}
                                    onSelect={() => setPendingTask({
                                        action: provider.enabled ? "disable" : "enable",
                                        provider,
                                    })}
                                >
                                    {provider.enabled ? "Disable" : "Enable"}
                                </Item>
                                <Item
                                    danger
                                    icon="remove"
                                    disabled={stale}
                                    onSelect={() => setPendingTask({action: "delete", provider})}
                                >
                                    Delete
                                </Item>
                            </>
                        )}
                    />
                </Section>
            )}
            {editing !== undefined && (
                <ProviderDialog
                    provider={editing === "new" ? undefined : editing}
                    onSaved={saved => {
                        setEditedProvider(undefined);

                        if (editing === "new") {
                            setAddedProvider(saved);
                        }
                    }}
                    onClose={() => setEditedProvider(undefined)}
                />
            )}
            {added !== undefined && (
                <Dialog open title={`${added.name} added`} onClose={() => setAddedProvider(undefined)}>
                    <div className="grid grid-cols-[minmax(0,1fr)] gap-4 overflow-y-auto px-5 pt-1 pb-5">
                        <p className="text-ink-soft">
                            Register this redirect address with the provider. Sign-ins fail until it is registered.
                        </p>
                        <Snippet value={added.callbackUrl} label="Copy redirect address" />
                    </div>
                    <footer className="flex justify-end border-t border-rule px-5 py-3">
                        <Button tone="primary" onClick={() => setAddedProvider(undefined)}>Done</Button>
                    </footer>
                </Dialog>
            )}
            {pending !== undefined && <TaskDialog task={pending} onClose={() => setPendingTask(undefined)} />}
        </>
    );
}

interface DialogProps {
    /** Undefined adds a provider. */
    readonly provider: Provider | undefined;
    readonly onSaved: (provider: Provider) => void;
    readonly onClose: () => void;
}

function ProviderDialog({provider, onSaved, onClose}: DialogProps): ReactElement {
    const [name, setProviderName] = useState(provider?.name ?? "");
    const [issuer, setIssuerAddress] = useState(provider?.issuer ?? "");
    const [identifier, setClientIdentifier] = useState(provider?.clientId ?? "");
    const [secret, setSecretValue] = useState("");
    const [scopes, setScopeText] = useState(provider?.scopes.join(" ") ?? "");
    const [claim, setClaimName] = useState(provider?.groupsClaim ?? "groups");
    const [provision, setProvisionAllowed] = useState(provider?.provision ?? false);
    const client = useQueryClient();
    const announce = useToast();

    const shared = {
        name: name.trim(),
        clientId: identifier.trim(),
        scopes: scopes.split(/\s+/).filter(scope => scope !== ""),
        groupsClaim: claim.trim(),
        provision,
        ...(secret === "" ? {} : {clientSecret: secret}),
    };

    const mutation = useMutation({
        mutationFn: () => provider === undefined
            ? unwrap(api.POST("/identity-providers", {body: {...shared, issuer: issuer.trim()}}))
            : unwrap(api.PATCH("/identity-providers/{providerId}", {
                params: {path: {providerId: provider.id}},
                body: shared,
            })),
        gcTime: 0,
        onSuccess: async saved => {
            announce(`${saved.name} saved`);

            onSaved(saved);

            await client.invalidateQueries({queryKey: providersQuery.queryKey});
        },
    });

    const complete: boolean = [shared.name, shared.clientId, shared.groupsClaim, issuer.trim()].every(Boolean);
    const stored: boolean = provider?.clientSecretSet === true;
    const title: string = provider === undefined ? "Add identity provider" : `Edit ${provider.name}`;

    return (
        <Dialog open title={title} onClose={onClose}>
            <Form
                action={provider === undefined ? "Add provider" : "Save changes"}
                busy={mutation.isPending}
                blocked={!complete}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name" hint="Shown on the sign-in page.">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setProviderName(event.target.value)}
                        />
                    )}
                </Field>
                <Field
                    label="Issuer"
                    hint={provider === undefined
                        ? "Exactly as the provider states it. Runtime reads its discovery document before saving."
                        : "The issuer cannot change. Add another provider instead."}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            type="url"
                            maxLength={1024}
                            disabled={provider !== undefined}
                            value={issuer}
                            onChange={event => setIssuerAddress(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Client ID">
                    {links => (
                        <Input
                            {...links}
                            code
                            maxLength={500}
                            value={identifier}
                            onChange={event => setClientIdentifier(event.target.value)}
                        />
                    )}
                </Field>
                <Field
                    label={stored ? "New client secret (optional)" : "Client secret (optional)"}
                    hint={stored
                        ? "A secret is stored and is never shown. Leave this empty to keep it."
                        : "Leave empty for a public client."}
                >
                    {links => (
                        <Input
                            {...links}
                            type="password"
                            autoComplete="new-password"
                            maxLength={4096}
                            value={secret}
                            onChange={event => setSecretValue(event.target.value)}
                        />
                    )}
                </Field>
                <Field
                    label="Extra scopes (optional)"
                    hint="Separated by spaces. openid, email, and profile are always requested. Many providers need
                        one more to send groups."
                >
                    {links => (
                        <Input {...links} code value={scopes} onChange={event => setScopeText(event.target.value)} />
                    )}
                </Field>
                <Field label="Groups claim" hint="The claim that lists a person's groups.">
                    {links => (
                        <Input
                            {...links}
                            code
                            maxLength={200}
                            value={claim}
                            onChange={event => setClaimName(event.target.value)}
                        />
                    )}
                </Field>
                <Checkbox
                    label="Create accounts at first sign-in"
                    note="Only for people whose address the provider has verified and no account uses. A new account
                        belongs to no workspace until it is added or a group mapping applies."
                    checked={provision}
                    onChange={setProvisionAllowed}
                />
            </Form>
        </Dialog>
    );
}

const TASKS: Readonly<Record<Action, {readonly verb: string; readonly past: string}>> = {
    enable: {verb: "Enable", past: "enabled"},
    disable: {verb: "Disable", past: "disabled"},
    delete: {verb: "Delete", past: "deleted"},
};

function TaskDialog({task, onClose}: {readonly task: Task; readonly onClose: () => void}): ReactElement {
    const {action, provider} = task;
    const {verb, past} = TASKS[action];
    const client = useQueryClient();
    const announce = useToast();
    const path = {providerId: provider.id};

    const mutation = useMutation({
        mutationFn: () => action === "delete"
            ? settle(api.DELETE("/identity-providers/{providerId}", {params: {path}}))
            : settle(api.PATCH("/identity-providers/{providerId}", {
                params: {path},
                body: {enabled: action === "enable"},
            })),
        onSuccess: async () => {
            announce(`${provider.name} ${past}`);

            onClose();

            await client.invalidateQueries({queryKey: providersQuery.queryKey});
        },
    });

    return (
        <Dialog open title={`${verb} ${provider.name}?`} onClose={onClose}>
            <Form
                action={`${verb} provider`}
                tone={action === "enable" ? "primary" : "danger"}
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {action === "enable" && "People can sign in through it again."}
                    {action === "disable" && "Nobody can sign in through it, and every session that began with it ends "
                        + "now, including yours if you signed in that way."}
                    {action === "delete" && "Every identity linked to it is removed. People with no password and no "
                        + "other provider need a reset code to sign in again. This cannot be undone."}
                </p>
                {isCode(mutation.error, "provider_in_use") && (
                    <p className="text-ink-soft">
                        Delete the group mappings that use it, in the Members settings of each workspace, and try again.
                    </p>
                )}
            </Form>
        </Dialog>
    );
}
