import {useMutation, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Textarea} from "@/ui/field";
import {Ledger, Cell} from "@/ui/ledger";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {extensionKeysQuery, useExtensionRefresh} from "./extension-queries";
import {clockTime} from "./extensions-text";

const PUBLISHER_PATTERN = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;

/** Trusted Ed25519 publisher keys. Revoking stops future signature trust; installed packages remain. */
export function PublisherKeysPanel(): ReactElement {
    const keys = useQuery(extensionKeysQuery);
    const refresh = useExtensionRefresh();
    const announce = useToast();
    const [adding, setAdding] = useState(false);
    const [publisher, setPublisher] = useState("");
    const [label, setLabel] = useState("");
    const [publicKey, setPublicKey] = useState("");
    const [revoking, setRevoking] = useState<Schema<"ExtensionPublisherKey"> | undefined>();
    const [localError, setLocalError] = useState<string | undefined>();

    const add = useMutation({
        mutationFn: () => unwrap(api.POST("/extensions/publisher-keys", {
            body: {
                publisher: publisher.trim(),
                publicKey: publicKey.trim(),
                ...(label.trim() === "" ? {} : {label: label.trim()}),
            },
        })),
        onSuccess: async key => {
            await refresh();
            setAdding(false);
            setPublisher("");
            setLabel("");
            setPublicKey("");
            announce(`Trusted a publisher key for ${key.publisher}`);
        },
    });

    const revoke = useMutation({
        mutationFn: (keyId: string) =>
            settle(api.DELETE("/extensions/publisher-keys/{keyId}", {params: {path: {keyId}}})),
        onSuccess: async () => {
            setRevoking(undefined);
            await refresh();
            announce("Revoked the publisher key");
        },
    });

    function openAdd(): void {
        add.reset();
        setLocalError(undefined);
        setAdding(true);
    }

    function submitAdd(): void {
        const name: string = publisher.trim();

        if (!PUBLISHER_PATTERN.test(name)) {
            setLocalError("Use lowercase letters, digits, and single hyphens, such as acme.");

            return;
        }

        if (publicKey.trim() === "") {
            setLocalError("Paste a PKIX PEM public key or a base64 raw Ed25519 public key.");

            return;
        }

        setLocalError(undefined);
        add.mutate();
    }

    if (keys.data === undefined && keys.error !== null) {
        return <Failure error={keys.error} subject="the publisher keys" retry={keys.refetch} />;
    }

    if (keys.data === undefined) {
        return <Pending rows={4} label="Loading publisher keys" />;
    }

    const items: readonly Schema<"ExtensionPublisherKey">[] = keys.data;

    return (
        <div>
            <Section
                title="Publisher keys"
                note={"Trusting a publisher's Ed25519 key lets packages signed with it install without an "
                    + "unsigned-package acknowledgement. Keys are matched by publisher and fingerprint. Revoking a key "
                    + "does not uninstall anything already installed."}
                actions={<Button tone="primary" icon="lock" onClick={openAdd}>Trust a key</Button>}
            >
                {items.length === 0 ? (
                    <Empty
                        title="No publisher keys are trusted"
                        action={<Button tone="primary" icon="lock" onClick={openAdd}>Trust a key</Button>}
                    >
                        Packages from any publisher need explicit confirmation until their signing key is trusted here.
                        Ask the publisher for the public key and verify its fingerprint through a separate channel.
                    </Empty>
                ) : (
                    <div className="overflow-x-auto">
                        <Ledger
                            label="Trusted publisher keys"
                            columns={["Publisher", "Label", "Fingerprint", "Added", "Status", ""]}
                        >
                            {items.map(key => (
                                <tr key={key.id}>
                                    <Cell>
                                        <span className="font-medium">{key.publisher}</span>
                                    </Cell>
                                    <Cell label="Label">
                                        {key.label === "" ? <span className="text-ink-mute">No label</span> : key.label}
                                    </Cell>
                                    <Cell label="Fingerprint">
                                        <code className="break-all font-mono text-note">{key.fingerprint}</code>
                                    </Cell>
                                    <Cell label="Added">
                                        {clockTime(key.createdAt)}
                                        <span className="mt-0.5 block text-note text-ink-mute">
                                            {`by ${key.author.name}`}
                                        </span>
                                    </Cell>
                                    <Cell label="Status">
                                        {key.revoked ? (
                                            <span className="text-ink-mute">
                                                Revoked
                                                {key.revokedAt === undefined ? "" : ` ${clockTime(key.revokedAt)}`}
                                            </span>
                                        ) : (
                                            <span className="font-medium text-ink">Trusted</span>
                                        )}
                                    </Cell>
                                    <Cell>
                                        {!key.revoked && (
                                            <Button
                                                small
                                                tone="quiet"
                                                aria-label={
                                                    `Revoke ${key.publisher} key ${key.fingerprint.slice(0, 12)}`
                                                }
                                                onClick={() => {
                                                    revoke.reset();
                                                    setRevoking(key);
                                                }}
                                            >
                                                Revoke
                                            </Button>
                                        )}
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
                    </div>
                )}
            </Section>

            <Dialog
                open={adding}
                wide
                title="Trust a publisher key"
                summary={"Runtime checks signatures with Ed25519 keys. Only trust a key whose fingerprint you "
                    + "confirmed with its publisher."}
                onClose={() => {
                    setAdding(false);
                    add.reset();
                }}
            >
                <Form
                    action="Trust key"
                    busy={add.isPending}
                    error={localError ?? add.error}
                    onSubmit={submitAdd}
                    onCancel={() => {
                        setAdding(false);
                        add.reset();
                    }}
                >
                    <Field
                        label="Publisher"
                        hint="The publisher part of a package identity, lowercase with hyphens, such as acme."
                    >
                        {links => (
                            <Input
                                {...links}
                                value={publisher}
                                maxLength={64}
                                placeholder="acme"
                                onChange={event => setPublisher(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field
                        label="Label"
                        hint="Optional. A note for people reading this list, such as the publisher's product name."
                    >
                        {links => (
                            <Input
                                {...links}
                                value={label}
                                maxLength={200}
                                onChange={event => setLabel(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field
                        label="Public key"
                        hint="A PKIX PEM public key (-----BEGIN PUBLIC KEY-----) or a base64 raw Ed25519 public key."
                    >
                        {links => (
                            <Textarea
                                {...links}
                                code
                                rows={5}
                                value={publicKey}
                                maxLength={4096}
                                spellCheck={false}
                                placeholder="MCowBQYDK2VwAyEA…"
                                onChange={event => setPublicKey(event.target.value)}
                            />
                        )}
                    </Field>
                </Form>
            </Dialog>

            <Dialog
                open={revoking !== undefined}
                title={revoking === undefined ? "Revoke publisher key?" : `Revoke the key for ${revoking.publisher}?`}
                summary={"Installed packages stay installed, but future packages signed with this key need "
                    + "confirmation as untrusted."}
                onClose={() => {
                    setRevoking(undefined);
                    revoke.reset();
                }}
            >
                {revoking !== undefined && (
                    <Form
                        action="Revoke key"
                        tone="danger"
                        busy={revoke.isPending}
                        error={revoke.error}
                        onSubmit={() => revoke.mutate(revoking.id)}
                        onCancel={() => {
                            setRevoking(undefined);
                            revoke.reset();
                        }}
                    >
                        <p className="break-all font-mono text-note text-ink-soft">{revoking.fingerprint}</p>
                        <Callout tone="warning">
                            <p>
                                Signatures made by this key will be treated as untrusted from now on. Packages that are
                                already installed keep working, and the revocation is recorded in the audit log.
                            </p>
                        </Callout>
                    </Form>
                )}
            </Dialog>
        </div>
    );
}
