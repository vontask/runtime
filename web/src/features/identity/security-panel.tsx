import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useNavigate, useRouterState} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, settle, unwrap, type Schema} from "@/api/client";
import {methodsQuery, securityQuery} from "@/api/queries";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Moment} from "@/ui/moment";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {CodeDialog} from "./code-dialog";
import {FactorDialog} from "./factor-dialog";
import {PasswordForm} from "./password-form";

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
            {!fresh && <Renewal />}
            <FactorSection security={security.data} />
            <IdentitySection security={security.data} providers={methods.data?.providers ?? []} />
            {password && (
                <Section title="Change password">
                    <PasswordForm email={user?.email} />
                </Section>
            )}
        </div>
    );
}

/** Second factors and linked identities change only soon after signing in. */
function Renewal(): ReactElement {
    const navigate = useNavigate();
    const next: string = useRouterState({select: ({location}) => location.pathname});

    return (
        <div className="mb-6 max-w-2xl">
            <Callout>
                <div className="flex flex-wrap items-center justify-between gap-3">
                    <span>You signed in a while ago. Sign in again to change second factors or linked identities.</span>
                    <Button small onClick={() => void navigate({to: "/sign-in", search: {next}})}>Sign in again</Button>
                </div>
            </Callout>
        </div>
    );
}

const KINDS: Readonly<Record<Schema<"SecondFactorKind">, string>> = {totp: "Authenticator app", passkey: "Passkey"};

function FactorSection({security}: {readonly security: Schema<"AccountSecurity">}): ReactElement {
    const {secondFactors: factors, recoveryCodes: remaining, passkeysAvailable: available, fresh, password} = security;
    const [task, setOpenTask] = useState<Task>();
    const [removed, setRemovedFactor] = useState<Factor>();

    return (
        <Section
            title="Second factors"
            note={factors.length === 0
                ? "After your password, Runtime also asks for something you have. Add one to protect your account."
                : "Runtime asks for one of these each time you sign in."}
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

interface IdentityProps {
    readonly security: Schema<"AccountSecurity">;
    readonly providers: readonly Schema<"ProviderOption">[];
}

function IdentitySection({security, providers}: IdentityProps): ReactElement | null {
    const {identities, fresh} = security;
    const client = useQueryClient();
    const announce = useToast();
    const linked: ReadonlySet<string> = new Set(identities.map(({providerId}) => providerId));

    const departure = useMutation({
        mutationFn: (providerId: string) => unwrap(api.POST("/me/identities", {body: {providerId}})),
        onSuccess: ({url}) => location.assign(url),
    });

    const removal = useMutation({
        mutationFn: ({id}: Identity) => settle(api.DELETE("/me/identities/{identityId}", {
            params: {path: {identityId: id}},
        })),
        onSuccess: (_, {providerName}) => announce(`${providerName} unlinked`),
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
                            onClick={() => removal.mutate(identity)}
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
            <div className="mt-3 max-w-2xl empty:hidden">
                <Refusal error={departure.error ?? removal.error} />
            </div>
            {isCode(removal.error, "last_sign_in_method") && (
                <p className="mt-2 text-note text-ink-mute">An administrator can issue a reset code that sets a password.</p>
            )}
        </Section>
    );
}
