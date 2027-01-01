import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, Navigate, useNavigate, useRouter, useSearch} from "@tanstack/react-router";
import {useEffect, useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {challengeQuery, methodsQuery, principalQuery, setupQuery} from "@/api/queries";
import {useBranding} from "@/features/branding/branding";
import {useThemePreview} from "@/features/extensions/theme/theme-provider";
import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";
import {Failure, Refusal} from "@/ui/notice";

import {ChallengeForm} from "./challenge-form";
import {clearDeparture, explainArrival, readDeparture, readDestination, storeDeparture} from "./entry";
import {Frame} from "./frame";

export function SignInPage(): ReactElement | null {
    const {endPreview} = useThemePreview();
    const setup = useQuery(setupQuery);
    const methods = useQuery(methodsQuery);
    const {applicationName, signInMessage} = useBranding();
    const next: string | undefined = useSearch({strict: false, select: search => search.next});
    const failure: string | undefined = useSearch({strict: false, select: search => search.error});
    const [departure] = useState(readDeparture);
    const returning: boolean = departure !== undefined && failure === undefined;

    // A provider sends the browser back here either signed in or with a second factor still to give.
    const principal = useQuery({...principalQuery, enabled: returning, retry: false});
    const owed = useQuery({...challengeQuery, enabled: returning && principal.isError});

    const [challenge, setOpenChallenge] = useState<Schema<"SignInChallenge">>();
    const [abandoned, setChallengeAbandoned] = useState(false);
    const client = useQueryClient();
    const router = useRouter();
    const navigate = useNavigate();
    const pending: Schema<"SignInChallenge"> | undefined = challenge ?? (abandoned ? undefined : owed.data);
    const arrived: boolean = returning && principal.isSuccess;

    useEffect(() => {
        endPreview();
    }, [endPreview]);

    function finish(): void {
        const destination: string = readDestination(departure ?? next);

        clearDeparture();

        // Anything cached belongs to whoever was signed in before.
        client.clear();
        router.history.replace(destination);
    }

    useEffect(() => {
        if (arrived) {
            clearDeparture();

            router.history.replace(readDestination(departure));
        }
    }, [arrived, departure, router]);

    function restart(): void {
        clearDeparture();
        setOpenChallenge(undefined);
        setChallengeAbandoned(true);

        void navigate({to: "/sign-in", search: next === undefined ? {} : {next}, replace: true});
    }

    if (setup.data?.required === true) {
        return <Navigate to="/setup" replace />;
    }

    if (isCode(setup.error, "unreachable")) {
        return (
            <Frame title="Sign in">
                <Failure error={setup.error} subject={applicationName} retry={setup.refetch} />
            </Frame>
        );
    }

    if (arrived || (returning && (principal.isPending || (principal.isError && owed.isPending)))) {
        return null;
    }

    if (pending !== undefined) {
        return (
            <Frame title="Confirm it is you" summary="Your account asks for a second factor.">
                <ChallengeForm challenge={pending} onDone={finish} onRestart={restart} />
            </Frame>
        );
    }

    return (
        <Frame title="Sign in" summary={next === undefined ? undefined : "Sign in again to continue."}>
            {signInMessage !== undefined && (
                <p className="mb-5 rounded-sm bg-sunk px-3 py-2 text-note whitespace-pre-line text-ink-soft">
                    {signInMessage}
                </p>
            )}
            <Entrance
                next={next}
                providers={methods.data?.providers ?? []}
                failure={explainArrival(failure)}
                onDone={finish}
                onChallenge={setOpenChallenge}
            />
        </Frame>
    );
}

interface EntranceProps {
    readonly next: string | undefined;
    readonly providers: readonly Schema<"ProviderOption">[];
    /** Why a sign-in through a provider failed. */
    readonly failure: Error | undefined;
    readonly onDone: () => void;
    readonly onChallenge: (challenge: Schema<"SignInChallenge">) => void;
}

function Entrance({next, providers, failure, onDone, onChallenge}: EntranceProps): ReactElement {
    const [email, setEmailAddress] = useState("");
    const [password, setPasswordText] = useState("");

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/sessions", {body: {email: email.trim(), password}})),
        gcTime: 0,
        onSuccess: result => {
            if ("methods" in result) {
                onChallenge(result);
            } else {
                onDone();
            }
        },
    });

    const departure = useMutation({
        mutationFn: (providerId: string) => unwrap(api.POST("/sign-ins", {body: {providerId}})),
        onSuccess: ({url}) => {
            storeDeparture(next);

            location.assign(url);
        },
    });

    return (
        <>
            <Refusal error={failure} />
            <form
                className="grid gap-4 not-first:mt-4"
                onSubmit={event => {
                    event.preventDefault();

                    mutation.mutate();
                }}
            >
                <Field label="Email address">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            required
                            type="email"
                            autoComplete="username"
                            value={email}
                            onChange={event => setEmailAddress(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Password">
                    {links => (
                        <Input
                            {...links}
                            required
                            type="password"
                            autoComplete="current-password"
                            value={password}
                            onChange={event => setPasswordText(event.target.value)}
                        />
                    )}
                </Field>
                <Refusal error={mutation.error} />
                <Button type="submit" tone="primary" className="h-10! w-full" busy={mutation.isPending}>Sign in</Button>
            </form>
            {providers.length > 0 && (
                <div className="mt-6 grid gap-2 border-t border-rule pt-6">
                    {providers.map(({id, name}) => (
                        <Button
                            key={id}
                            className="h-10! w-full"
                            busy={departure.isPending && departure.variables === id}
                            disabled={departure.isPending || departure.isSuccess}
                            onClick={() => departure.mutate(id)}
                        >
                            Continue with {name}
                        </Button>
                    ))}
                    <Refusal error={departure.error} />
                </div>
            )}
            <p className="mt-6 text-note text-ink-mute">
                If you cannot sign in, an administrator can give you a reset code.
                {" "}
                <Link to="/-/reset" className="text-ink-soft underline hover:text-ink">Use a reset code</Link>
            </p>
        </>
    );
}
