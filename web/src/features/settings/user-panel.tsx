import {useMutation, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {securityQuery, usersQuery} from "@/api/queries";
import {Renewal} from "@/features/identity/renewal";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {DataTable} from "@/ui/data-table";
import {Checkbox} from "@/ui/field";
import {Item} from "@/ui/menu";
import {formatExact, Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {SearchField, Toolbar} from "@/ui/toolbar";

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
    const [search, setSearchText] = useState("");
    const stale: boolean = security.data?.fresh === false;

    return (
        <>
            {stale && <Renewal>You signed in a while ago. Sign in again to issue a reset code.</Renewal>}
            {users.error !== null && <Failure error={users.error} subject="user accounts" retry={users.refetch} />}
            {users.data === undefined && users.error === null && <Pending />}
            {users.data !== undefined && (
                <>
                    <Toolbar label="User accounts">
                        <SearchField
                            label="Find an account"
                            placeholder="Name or email"
                            value={search}
                            onChange={setSearchText}
                        />
                    </Toolbar>
                    <DataTable
                        label="User accounts"
                        rows={users.data.filter(({user}) =>
                            `${user.name} ${user.email}`.toLowerCase().includes(search.trim().toLowerCase()))}
                        identify={account => account.user.id}
                        describe={account => account.user.name}
                        order="person"
                        columns={[
                            {
                                key: "person",
                                label: "Person",
                                sort: account => account.user.name,
                                render: ({user}) => (
                                    <>
                                        <span className="font-medium break-words">{user.name}</span>
                                        <span className="block text-note break-all text-ink-mute">
                                            {user.email}
                                            {user.administrator && ", installation administrator"}
                                        </span>
                                    </>
                                ),
                            },
                            {key: "signs-in", label: "Signs in with", render: describeSignIn},
                            {
                                key: "created",
                                label: "Created",
                                sort: account => account.createdAt,
                                render: account => <Moment at={account.createdAt} />,
                            },
                        ]}
                        menu={account => (
                            <Item
                                disabled={stale}
                                note={stale ? "Sign in again first" : undefined}
                                onSelect={() => setResetAccount(account)}
                            >
                                Issue a reset code
                            </Item>
                        )}
                    />
                </>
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
