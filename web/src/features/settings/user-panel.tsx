import {useMutation, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {securityQuery, usersQuery} from "@/api/queries";
import {Renewal} from "@/features/identity/renewal";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {formatExact, Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

type Account = Schema<"UserAccount">;

export function describeSignIn({password, secondFactor, providers}: Account): string {
    const methods: readonly string[] = [...(password ? ["Password"] : []), ...providers];
    const listed: string = methods.length === 0 ? "No way to sign in" : methods.join(", ");

    return secondFactor ? `${listed}, with a second factor` : listed;
}

export function UserPanel(): ReactElement {
    const users = useQuery(usersQuery);
    const security = useQuery(securityQuery);
    const [chosen, setResetAccount] = useState<Account>();
    const stale: boolean = security.data?.fresh === false;

    return (
        <>
            {stale && <Renewal>You signed in a while ago. Sign in again to issue a reset code.</Renewal>}
            {users.error !== null && <Failure error={users.error} subject="user accounts" retry={users.refetch} />}
            {users.data === undefined && users.error === null && <Pending />}
            {users.data !== undefined && (
                <Section
                    title="User accounts"
                    note="Every account of this installation. Workspace access is granted separately, under Members."
                >
                    <Ledger label="User accounts" columns={["Person", "Signs in with", "Created", ""]}>
                        {users.data.map(account => (
                            <tr key={account.user.id}>
                                <Cell>
                                    <p className="font-medium break-words">{account.user.name}</p>
                                    <p className="text-note break-all text-ink-mute">
                                        {account.user.email}
                                        {account.user.administrator && ", installation administrator"}
                                    </p>
                                </Cell>
                                <Cell label="Signs in with">{describeSignIn(account)}</Cell>
                                <Cell label="Created"><Moment at={account.createdAt} /></Cell>
                                <Cell>
                                    <Button
                                        small
                                        disabled={stale}
                                        aria-label={`Issue a reset code for ${account.user.name}`}
                                        onClick={() => setResetAccount(account)}
                                    >
                                        Reset
                                    </Button>
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                </Section>
            )}
            {chosen !== undefined && <ResetDialog account={chosen} onClose={() => setResetAccount(undefined)} />}
        </>
    );
}

interface DialogProps {
    readonly account: Account;
    readonly onClose: () => void;
}

function ResetDialog({account, onClose}: DialogProps): ReactElement {
    const {id, name, email} = account.user;
    const [clearing, setClearingRequested] = useState(false);

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/users/{userId}/reset", {
            params: {path: {userId: id}},
            body: {clearSecondFactors: clearing},
        })),
        gcTime: 0,
    });

    const reset: Schema<"AccountReset"> | undefined = mutation.data;

    if (reset !== undefined) {
        return (
            <Dialog open title={`Reset code for ${name}`} onClose={onClose}>
                <div className="grid grid-cols-[minmax(0,1fr)] gap-4 overflow-y-auto px-5 pt-1 pb-5">
                    <Snippet value={reset.code} label="Copy reset code" />
                    <p className="text-ink-soft">
                        Pass it to {email} yourself, because Runtime sends no email. It is not shown again, works once,
                        and expires at {formatExact(reset.expiresAt)}. They enter it at
                        {" "}
                        <code className="font-mono text-code break-all">{`${location.origin}/-/reset`}</code>.
                    </p>
                </div>
                <footer className="flex justify-end border-t border-rule px-5 py-3">
                    <Button tone="primary" onClick={onClose}>Done</Button>
                </footer>
            </Dialog>
        );
    }

    return (
        <Dialog open title={`Reset ${name}'s password?`} onClose={onClose}>
            <Form
                action="Issue reset code"
                tone={clearing ? "danger" : "primary"}
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    The code lets whoever holds it set a new password within an hour. Nothing changes until it is used,
                    and then every session of the account ends.
                </p>
                <p className="text-ink-soft">
                    Linked identities and API tokens survive a reset. If the account may have been taken over, ask its
                    owner to unlink identities they do not recognise and to revoke the tokens created from the account.
                </p>
                <Checkbox
                    label="Also remove second factors"
                    note="For somebody who has lost their authenticator and recovery codes."
                    checked={clearing}
                    onChange={setClearingRequested}
                />
            </Form>
        </Dialog>
    );
}
