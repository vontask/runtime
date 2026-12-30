import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Navigate, useRouter, useSearch} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap} from "@/api/client";
import {setupQuery} from "@/api/queries";
import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";
import {Failure, Refusal} from "@/ui/notice";

import {readDestination} from "./entry";
import {Frame} from "./frame";

export function SignInPage(): ReactElement {
    const setup = useQuery(setupQuery);
    const next: string | undefined = useSearch({strict: false, select: search => search.next});
    const [email, setEmailAddress] = useState("");
    const [password, setPasswordText] = useState("");
    const client = useQueryClient();
    const router = useRouter();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/sessions", {body: {email: email.trim(), password}})),
        gcTime: 0,
        onSuccess: () => {
            // Anything cached belongs to whoever was signed in before.
            client.clear();

            router.history.replace(readDestination(next));
        },
    });

    if (setup.data?.required === true) {
        return <Navigate to="/setup" replace />;
    }

    if (isCode(setup.error, "unreachable")) {
        return (
            <Frame title="Sign in">
                <Failure error={setup.error} subject="Runtime" retry={setup.refetch} />
            </Frame>
        );
    }

    return (
        <Frame title="Sign in" summary={next === undefined ? undefined : "Your session ended. Sign in to continue."}>
            <form
                className="grid gap-4"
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
        </Frame>
    );
}
