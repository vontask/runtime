import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, settle, unwrap, type Schema} from "@/api/client";
import {methodsQuery, securityQuery, sshKeysQuery} from "@/api/queries";
import {useBranding} from "@/features/branding/branding";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Textarea} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {CodeDialog} from "./code-dialog";
import {FactorDialog} from "./factor-dialog";
import {PasswordForm} from "./password-form";
import {Renewal} from "./renewal";

type Factor = Schema<"SecondFactor">;
type Identity = Schema<"LinkedIdentity">;
type Task = "app" | "passkey" | "codes";

/** Everything about how one person signs in. */
export function SecurityPanel({user}: {readonly user: Schema<"User"> | undefined}): ReactElement {
    const security = useQuery(securityQuery);
    const methods = useQuery(methodsQuery);

    if (security.error !== null) {
        return <Failure error={security.error} subject="how you sign in" retry={security.refetch} />;
    }

    if (security.data === undefined) {
        return <Pending />;
    }

    const {password, fresh} = security.data;

    return (
        <div>
            {!fresh && (
                <Renewal>
                    You signed in a while ago. Sign in again to change second factors or linked identities.
                </Renewal>
            )}
            <FactorSection security={security.data} />
            <SshKeySection fresh={fresh} email={user?.email} />
            <IdentitySection security={security.data} providers={methods.data?.providers ?? []} />
            {password && (
                <Section title="Change password">
                    <PasswordForm email={user?.email} />
                </Section>
            )}
        </div>
    );
}

const KINDS: Readonly<Record<Schema<"SecondFactorKind">, string>> = {totp: "Authenticator app", passkey: "Passkey"};

function FactorSection({security}: {readonly security: Schema<"AccountSecurity">}): ReactElement {
    const {secondFactors: factors, recoveryCodes: remaining, passkeysAvailable: available, fresh, password} = security;
    const [task, setOpenTask] = useState<Task>();
    const [removed, setRemovedFactor] = useState<Factor>();
    const {applicationName} = useBranding();

    return (
        <Section
            title="Second factors"
            note={factors.length === 0
                ? `After your password, ${applicationName} also asks for something you have. `
                    + "Add one to protect your account."
                : `${applicationName} asks for one of these each time you sign in.`}
            actions={(
                <>
                    {available && <Button disabled={!fresh} onClick={() => setOpenTask("passkey")}>Add passkey</Button>}
                    <Button disabled={!fresh} onClick={() => setOpenTask("app")}>Add authenticator app</Button>
                </>
            )}
        >
            {factors.length > 0 && (
                <ul className="border-t border-edge">
                    {factors.map(factor => (
                        <li
                            key={factor.id}
                            className="flex items-center justify-between gap-4 border-b border-rule py-3"
                        >
                            <div className="min-w-0">
                                <p className="font-medium break-words">{factor.name}</p>
                                <p className="text-note text-ink-mute">
                                    {KINDS[factor.kind]}, added <Moment at={factor.createdAt} />
                                    {factor.lastUsedAt !== undefined && <>, used <Moment at={factor.lastUsedAt} /></>}
                                </p>
                            </div>
                            <Button
                                small
                                tone="quiet"
                                disabled={!fresh}
                                aria-label={`Remove ${factor.name}`}
                                onClick={() => setRemovedFactor(factor)}
                            >
                                Remove
                            </Button>
                        </li>
                    ))}
                    <li className="flex items-center justify-between gap-4 border-b border-rule py-3">
                        <div>
                            <p className="font-medium">Recovery codes</p>
                            <p className={`text-note ${remaining < 3 ? "text-warn" : "text-ink-mute"}`}>
                                {remaining === 0 ? "None left" : `${remaining} left`}
                            </p>
                        </div>
                        <Button
                            small
                            tone="quiet"
                            disabled={!fresh}
                            aria-label="Replace recovery codes"
                            onClick={() => setOpenTask("codes")}
                        >
                            Replace
                        </Button>
                    </li>
                </ul>
            )}
            {(task === "app" || task === "passkey") && (
                <FactorDialog kind={task === "app" ? "totp" : "passkey"} onClose={() => setOpenTask(undefined)} />
            )}
            {task === "codes" && <CodeDialog onClose={() => setOpenTask(undefined)} />}
            {removed !== undefined && (
                <RemovalDialog
                    factor={removed}
                    last={factors.length === 1}
                    password={password}
                    onClose={() => setRemovedFactor(undefined)}
                />
            )}
        </Section>
    );
}

interface RemovalProps {
    readonly factor: Factor;
    readonly last: boolean;
    readonly password: boolean;
    readonly onClose: () => void;
}

function RemovalDialog({factor, last, password, onClose}: RemovalProps): ReactElement {
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/me/second-factors/{factorId}", {params: {path: {factorId: factor.id}}})),
        onSuccess: async () => {
            announce(`${factor.name} removed`);

            onClose();

            await client.invalidateQueries({queryKey: securityQuery.queryKey});
        },
    });

    return (
        <Dialog open title={`Remove ${factor.name}?`} onClose={onClose}>
            <Form
                action="Remove"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    {last
                        ? `This is your only second factor. Without it, your ${password ? "password" : "provider"} `
                            + "alone signs you in, and your recovery codes stop working."
                        : "You can no longer sign in with it. Your other second factors stay."}
                </p>
            </Form>
        </Dialog>
    );
}

type SshKey = Schema<"SshKey">;

function SshKeySection({fresh, email}: {readonly fresh: boolean; readonly email?: string}): ReactElement {
    const keys = useQuery(sshKeysQuery);
    const client = useQueryClient();
    const announce = useToast();
    const [adding, setAdding] = useState(false);
    const [removed, setRemoved] = useState<SshKey>();

    const removal = useMutation({
        mutationFn: (key: SshKey) => settle(api.DELETE("/me/ssh-keys/{sshKeyId}", {
            params: {path: {sshKeyId: key.id}},
        })),
        onSuccess: async (_, key) => {
            announce(`${key.name} removed`);

            setRemoved(undefined);

            await client.invalidateQueries({queryKey: sshKeysQuery.queryKey});
        },
    });

    if (keys.error !== null) {
        return <Failure error={keys.error} subject="SSH keys" retry={keys.refetch} />;
    }

    const items = keys.data?.items ?? [];

    return (
        <Section
            title="SSH keys"
            note={email === undefined
                ? "Add a public key to sign in to SFTP with it instead of your password."
                : `Add a public key to sign in to SFTP as ${email} with it instead of your password.`}
            actions={<Button disabled={!fresh} onClick={() => setAdding(true)}>Add SSH key</Button>}
        >
            {items.length > 0 && (
                <ul className="border-t border-edge">
                    {items.map(key => (
                        <li key={key.id} className="flex items-center justify-between gap-4 border-b border-rule py-3">
                            <div className="min-w-0">
                                <p className="font-medium break-words">{key.name}</p>
                                <p className="text-note break-all text-ink-mute">
                                    {key.algorithm}, {key.fingerprint}, added <Moment at={key.createdAt} />
                                    {key.lastUsedAt !== undefined && <>, used <Moment at={key.lastUsedAt} /></>}
                                    {key.expiresAt !== undefined && <>, expires <Moment at={key.expiresAt} /></>}
                                </p>
                            </div>
                            <Button
                                small
                                tone="quiet"
                                disabled={!fresh || removal.isPending}
                                aria-label={`Remove SSH key ${key.name}`}
                                onClick={() => setRemoved(key)}
                            >
                                Remove
                            </Button>
                        </li>
                    ))}
                </ul>
            )}
            <div className="mt-3 max-w-2xl empty:hidden">
                <Refusal error={removal.error} />
            </div>
            {adding && <SshKeyDialog onClose={() => setAdding(false)} />}
            {removed !== undefined && (
                <Dialog open title={`Remove ${removed.name}?`} onClose={() => setRemoved(undefined)}>
                    <Form
                        action="Remove"
                        tone="danger"
                        busy={removal.isPending}
                        error={removal.error}
                        onSubmit={() => removal.mutate(removed)}
                        onCancel={() => setRemoved(undefined)}
                    >
                        <p>The key stops working at once, including for SFTP sessions that are already open.</p>
                    </Form>
                </Dialog>
            )}
        </Section>
    );
}

function SshKeyDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const [name, setName] = useState("");
    const [publicKey, setPublicKey] = useState("");
    const client = useQueryClient();
    const announce = useToast();

    const creation = useMutation({
        mutationFn: () => unwrap(api.POST("/me/ssh-keys", {
            body: {name: name.trim(), publicKey: publicKey.trim()},
        })),
        onSuccess: async key => {
            announce(`${key.name} added`);

            onClose();

            await client.invalidateQueries({queryKey: sshKeysQuery.queryKey});
        },
    });

    return (
        <Dialog
            open
            title="Add SSH key"
            summary="Paste one OpenSSH public key, such as the contents of id_ed25519.pub."
            onClose={onClose}
        >
            <Form
                action="Add key"
                busy={creation.isPending}
                blocked={name.trim() === "" || publicKey.trim() === ""}
                error={creation.error}
                onSubmit={() => creation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name" hint="Such as the computer that holds the private key.">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setName(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Public key" hint="Only the .pub file, never the private key.">
                    {links => (
                        <Textarea
                            {...links}
                            code
                            rows={4}
                            value={publicKey}
                            onChange={event => setPublicKey(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface IdentityProps {
    readonly security: Schema<"AccountSecurity">;
    readonly providers: readonly Schema<"ProviderOption">[];
}

function IdentitySection({security, providers}: IdentityProps): ReactElement | null {
    const {identities, fresh} = security;
    const client = useQueryClient();
    const announce = useToast();
    const [unlinked, setUnlinkedIdentity] = useState<Identity>();
    const linked: ReadonlySet<string> = new Set(identities.map(({providerId}) => providerId));

    const departure = useMutation({
        mutationFn: (providerId: string) => unwrap(api.POST("/me/identities", {body: {providerId}})),
        onSuccess: ({url}) => location.assign(url),
    });

    const removal = useMutation({
        mutationFn: ({id}: Identity) => settle(api.DELETE("/me/identities/{identityId}", {
            params: {path: {identityId: id}},
        })),
        onSuccess: (_, {providerName}) => {
            setUnlinkedIdentity(undefined);
            announce(`${providerName} unlinked`);
        },
        onSettled: () => client.invalidateQueries({queryKey: securityQuery.queryKey}),
    });

    if (identities.length === 0 && providers.length === 0) {
        return null;
    }

    return (
        <Section title="Linked identities" note="Sign in through an identity provider instead of with a password.">
            <ul className="border-t border-edge">
                {identities.map(identity => (
                    <li key={identity.id} className="flex items-center justify-between gap-4 border-b border-rule py-3">
                        <div className="min-w-0">
                            <p className="font-medium">{identity.providerName}</p>
                            <p className="text-note break-words text-ink-mute">
                                {identity.email !== undefined && `${identity.email}, `}
                                linked <Moment at={identity.createdAt} />
                            </p>
                        </div>
                        <Button
                            small
                            tone="quiet"
                            disabled={!fresh || removal.isPending}
                            aria-label={`Unlink ${identity.providerName}`}
                            onClick={() => setUnlinkedIdentity(identity)}
                        >
                            Unlink
                        </Button>
                    </li>
                ))}
                {providers.filter(({id}) => !linked.has(id)).map(({id, name}) => (
                    <li key={id} className="flex items-center justify-between gap-4 border-b border-rule py-3">
                        <p>{name}</p>
                        <Button
                            small
                            disabled={!fresh || departure.isPending || departure.isSuccess}
                            aria-label={`Link ${name}`}
                            onClick={() => departure.mutate(id)}
                        >
                            Link
                        </Button>
                    </li>
                ))}
            </ul>
            {unlinked !== undefined && removal.error === null && (
                <Dialog open title={`Unlink ${unlinked.providerName}?`} onClose={() => setUnlinkedIdentity(undefined)}>
                    <Form
                        action="Unlink"
                        tone="danger"
                        busy={removal.isPending}
                        error={removal.error}
                        onSubmit={() => removal.mutate(unlinked)}
                        onCancel={() => setUnlinkedIdentity(undefined)}
                    >
                        <p>You can no longer sign in with it. You can link it again later.</p>
                    </Form>
                </Dialog>
            )}
            <div className="mt-3 max-w-2xl empty:hidden">
                <Refusal error={departure.error ?? removal.error} />
            </div>
            {isCode(removal.error, "last_sign_in_method") && (
                <p className="mt-2 text-note text-ink-mute">An administrator can issue a reset code that sets a password.</p>
            )}
        </Section>
    );
}
