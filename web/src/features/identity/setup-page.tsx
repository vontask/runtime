import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Navigate, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap} from "@/api/client";
import {setupQuery} from "@/api/queries";
import {useBranding} from "@/features/branding/branding";
import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";
import {Failure, Refusal} from "@/ui/notice";

import {Frame} from "./frame";

export function SetupPage(): ReactElement | null {
    const setup = useQuery(setupQuery);
    const {applicationName} = useBranding();
    const [token, setSetupToken] = useState("");
    const [name, setAdministratorName] = useState("");
    const [email, setEmailAddress] = useState("");
    const [password, setPasswordText] = useState("");
    const client = useQueryClient();
    const navigate = useNavigate();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/setup", {
            body: {token: token.trim(), name: name.trim(), email: email.trim(), password},
        })),
        gcTime: 0,
        onSuccess: async () => {
            client.clear();

            await navigate({to: "/", replace: true});
        },
        onError: error => {
            if (isCode(error, "setup_complete")) {
                void setup.refetch();
            }
        },
    });

    if (setup.error !== null) {
        return (
            <Frame title={`Set up ${applicationName}`}>
                <Failure error={setup.error} subject={applicationName} retry={setup.refetch} />
            </Frame>
        );
    }

    if (setup.data === undefined) {
        return null;
    }

    if (!setup.data.required) {
        return <Navigate to="/sign-in" replace />;
    }

    return (
        <Frame title={`Set up ${applicationName}`} summary="Create the first administrator for this installation.">
            <form
                className="grid gap-4"
                onSubmit={event => {
                    event.preventDefault();

                    mutation.mutate();
                }}
            >
                <Field
                    label="Setup token"
                    hint={(
                        <>
                            The value of <code className="font-mono">RUNTIME_SETUP_TOKEN</code>, or the token the server
                            wrote to its log when it started.
                        </>
                    )}
                >
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            required
                            code
                            value={token}
                            onChange={event => setSetupToken(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Your name">
                    {links => (
                        <Input
                            {...links}
                            required
                            autoComplete="name"
                            maxLength={100}
                            value={name}
                            onChange={event => setAdministratorName(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Email address">
                    {links => (
                        <Input
                            {...links}
                            required
                            type="email"
                            autoComplete="username"
                            maxLength={254}
                            value={email}
                            onChange={event => setEmailAddress(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Password" hint="At least 12 characters.">
                    {links => (
                        <Input
                            {...links}
                            required
                            type="password"
                            autoComplete="new-password"
                            minLength={12}
                            value={password}
                            onChange={event => setPasswordText(event.target.value)}
                        />
                    )}
                </Field>
                <Refusal error={mutation.error} />
                <Button type="submit" tone="primary" className="h-10! w-full" busy={mutation.isPending}>
                    Create administrator
                </Button>
            </form>
        </Frame>
    );
}
