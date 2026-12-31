import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle, unwrap, type Schema} from "@/api/client";
import {grantsQuery, tokensQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select, Textarea} from "@/ui/field";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {GrantDialog, type GrantSubject} from "./grant-dialog";
import {GrantList} from "./grant-list";

type Token = Schema<"Token">;

const DAY = 86_400_000;

const LIFETIMES: readonly (readonly [number, string])[] = [
    [30, "30 days"],
    [90, "90 days"],
    [365, "1 year"],
    [0, "Never"],
];

export function TokenPanel(): ReactElement {
    const {id, holds} = useWorkspace();
    const tokens = useQuery(tokensQuery(id));
    const grants = useQuery({...grantsQuery(id), enabled: holds("access.manage")});
    const [creating, setCreatorOpen] = useState(false);
    const [granting, setGrantSubject] = useState<GrantSubject>();
    const [revoking, setRevokedToken] = useState<Token>();

    const create: ReactElement = (
        <Button tone="primary" icon="add" onClick={() => setCreatorOpen(true)}>New token</Button>
    );

    return (
        <>
            {tokens.error !== null && <Failure error={tokens.error} subject="API tokens" retry={tokens.refetch} />}
            {tokens.isPending && <Pending />}
            {tokens.data?.length === 0 && (
                <Empty title="No API tokens" action={create}>
                    A token lets a script or pipeline use Runtime without a person signing in. It has only the access
                    you grant it.
                </Empty>
            )}
            {tokens.data !== undefined && tokens.data.length > 0 && (
                <Section title="API tokens" actions={create}>
                    <ul className="border-t border-edge">
                        {tokens.data.map(token => (
                            <li
                                key={token.id}
                                className="grid gap-x-8 gap-y-2 border-b border-rule py-3.5 lg:grid-cols-[16rem_minmax(0,1fr)_auto]"
                            >
                                <div>
                                    <p className="font-semibold">{token.name}</p>
                                    <p className="text-note text-ink-mute">
                                        {token.lastUsedAt === undefined
                                            ? "Never used"
                                            : <>Used <Moment at={token.lastUsedAt} /></>}
                                        , acts for {token.ownerName}
                                        {token.expiresAt !== undefined
                                            && <>, expires <Moment at={token.expiresAt} /></>}
                                    </p>
                                    {token.networks !== undefined && (
                                        <p className="text-note break-words text-ink-mute">
                                            Only from
                                            {" "}
                                            <span className="font-mono">{token.networks.join(", ")}</span>
                                        </p>
                                    )}
                                </div>
                                {grants.data === undefined
                                    ? <span />
                                    : (
                                        <GrantList
                                            grants={grants.data.filter(({subject}) => subject.kind === "token"
                                                && subject.id === token.id)}
                                        />
                                    )}
                                <div className="flex items-start gap-1">
                                    {holds("access.manage") && (
                                        <Button
                                            small
                                            onClick={() => setGrantSubject({
                                                kind: "token",
                                                id: token.id,
                                                name: token.name,
                                            })}
                                        >
                                            Grant access
                                        </Button>
                                    )}
                                    <Button small tone="quiet" onClick={() => setRevokedToken(token)}>Revoke</Button>
                                </div>
                            </li>
                        ))}
                    </ul>
                </Section>
            )}
            {creating && (
                <CreateDialog
                    onClose={() => setCreatorOpen(false)}
                    onGrant={token => {
                        setCreatorOpen(false);
                        setGrantSubject({kind: "token", id: token.id, name: token.name});
                    }}
                />
            )}
            {granting !== undefined && <GrantDialog subject={granting} onClose={() => setGrantSubject(undefined)} />}
            {revoking !== undefined && <RevokeDialog token={revoking} onClose={() => setRevokedToken(undefined)} />}
        </>
    );
}

interface CreateProps {
    readonly onClose: () => void;
    readonly onGrant: (token: Token) => void;
}

function CreateDialog({onClose, onGrant}: CreateProps): ReactElement {
    const {id, holds} = useWorkspace();
    const [name, setTokenName] = useState("");
    const [days, setLifetimeDays] = useState(90);
    const [addresses, setAllowedAddresses] = useState("");
    const client = useQueryClient();

    const networks: string[] = addresses.split(/[\s,]+/).filter(address => address !== "");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/tokens", {
            params: {path: {workspaceId: id}},
            body: {
                name: name.trim(),
                ...(days === 0 ? {} : {expiresAt: new Date(Date.now() + days * DAY).toISOString()}),
                ...(networks.length === 0 ? {} : {networks}),
            },
        })),
        gcTime: 0,
        onSuccess: () => client.invalidateQueries({queryKey: [id, "token"]}),
    });

    const created: Schema<"TokenCreated"> | undefined = mutation.data;

    if (created !== undefined) {
        return (
            <Dialog open title={`Token for ${created.token.name}`} onClose={onClose}>
                <div className="grid grid-cols-[minmax(0,1fr)] gap-4 overflow-y-auto px-5 pt-1 pb-5">
                    <Snippet value={created.value} label="Copy token" />
                    <p className="text-ink-soft">
                        Copy it now, because it is not shown again. It can do nothing until you grant it access.
                    </p>
                </div>
                <footer className="flex justify-end gap-2 border-t border-rule px-5 py-3">
                    <Button tone="quiet" onClick={onClose}>Done</Button>
                    {holds("access.manage") && (
                        <Button tone="primary" onClick={() => onGrant(created.token)}>Grant access</Button>
                    )}
                </footer>
            </Dialog>
        );
    }

    return (
        <Dialog open title="New API token" onClose={onClose}>
            <Form
                action="Create token"
                busy={mutation.isPending}
                blocked={name.trim() === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Name" hint="Say what uses it, so you know later whether it can be revoked.">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setTokenName(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Expires after">
                    {links => (
                        <Select {...links} value={days} onChange={event => setLifetimeDays(Number(event.target.value))}>
                            {LIFETIMES.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
                        </Select>
                    )}
                </Field>
                <Field
                    label="Allowed addresses (optional)"
                    hint="One on each line, such as 203.0.113.7 or 10.0.0.0/8. Empty allows every address."
                >
                    {links => (
                        <Textarea
                            {...links}
                            code
                            rows={3}
                            value={addresses}
                            onChange={event => setAllowedAddresses(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface RevokeProps {
    readonly token: Token;
    readonly onClose: () => void;
}

function RevokeDialog({token, onClose}: RevokeProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.DELETE("/workspaces/{workspaceId}/tokens/{tokenId}", {
            params: {path: {workspaceId: id, tokenId: token.id}},
        })),
        onSuccess: async () => {
            announce(`${token.name} revoked`);

            onClose();

            await client.invalidateQueries({queryKey: [id, "token"]});
        },
    });

    return (
        <Dialog open title={`Revoke ${token.name}?`} onClose={onClose}>
            <Form
                action="Revoke"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>Anything that uses this token loses access immediately. This cannot be undone.</p>
            </Form>
        </Dialog>
    );
}
