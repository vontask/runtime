import {useMutation, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Textarea} from "@/ui/field";
import {DataTable, type Column} from "@/ui/data-table";
import {Item} from "@/ui/menu";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {PageActions, Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {extensionKeysQuery, useExtensionRefresh} from "./extension-queries";
import {clockTime} from "./extensions-text";

type Key = Schema<"ExtensionPublisherKey">;

const COLUMNS: readonly Column<Key>[] = [
    {
        key: "publisher",
        label: "Publisher",
        sort: key => key.publisher,
        render: key => <span className="font-medium">{key.publisher}</span>,
    },
    {
        key: "label",
        label: "Label",
        sort: key => key.label,
        render: key => key.label === "" ? <span className="text-ink-mute">No label</span> : key.label,
    },
    {
        key: "fingerprint",
        label: "Fingerprint",
        above: "lg",
        render: key => <code className="break-all font-mono text-note">{key.fingerprint}</code>,
    },
    {
        key: "added",
        label: "Added",
        above: "xl",
        sort: key => key.createdAt,
        render: key => `${clockTime(key.createdAt)} by ${key.author.name}`,
    },
    {
        key: "status",
        label: "Status",
        sort: key => key.revoked ? 1 : 0,
        render: key => key.revoked ? <span className="text-ink-mute">Revoked</span> : "Trusted",
    },
];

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
            <PageActions>
                {items.length > 0 && <Button tone="primary" icon="lock" onClick={openAdd}>Trust a key</Button>}
            </PageActions>
            <Section
                title="Publisher keys"
                note="Packages signed with a trusted key install without an extra confirmation."
            >
                {items.length === 0 ? (
                    <Empty
                        title="No publisher keys are trusted"
                        action={<Button tone="primary" icon="lock" onClick={openAdd}>Trust a key</Button>}
                    >
                        Ask the publisher for the public key and check its fingerprint through a separate channel.
                    </Empty>
                ) : (
                    <DataTable
                        label="Trusted publisher keys"
                        rows={items}
                        columns={COLUMNS}
                        order="publisher"
                        identify={key => key.id}
                        describe={key => `${key.publisher} key ${key.fingerprint.slice(0, 12)}`}
                        menu={key => (
                            <>
                                <Item
                                    icon="copy"
                                    onSelect={() => void navigator.clipboard.writeText(key.fingerprint)}
                                >
                                    Copy fingerprint
                                </Item>
                                {!key.revoked && (
                                    <Item
                                        danger
                                        icon="remove"
                                        onSelect={() => {
                                            revoke.reset();
                                            setRevoking(key);
                                        }}
                                    >
                                        Revoke…
                                    </Item>
                                )}
                            </>
                        )}
                    />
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
