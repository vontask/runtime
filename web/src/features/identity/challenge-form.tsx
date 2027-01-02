import {useMutation} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";
import {Refusal} from "@/ui/notice";

import {answerPasskey, supportsPasskeys} from "./passkey";

type Method = "passkey" | "code" | "recovery";

const METHODS: Readonly<Record<Method, string>> = {
    passkey: "Use a passkey",
    code: "Use an authenticator app",
    recovery: "Use a recovery code",
};

function listMethods({methods, passkey, recoveryCodes}: Schema<"SignInChallenge">): readonly Method[] {
    return [
        ...(methods.includes("passkey") && passkey !== undefined && supportsPasskeys() ? ["passkey" as const] : []),
        ...(methods.includes("totp") ? ["code" as const] : []),
        ...(recoveryCodes ? ["recovery" as const] : []),
    ];
}

interface ChallengeProps {
    readonly challenge: Schema<"SignInChallenge">;
    readonly onDone: () => void;
    /** Abandons this sign-in and starts another. */
    readonly onRestart: () => void;
}

/** The second step of signing in. */
export function ChallengeForm({challenge, onDone, onRestart}: ChallengeProps): ReactElement {
    const methods: readonly Method[] = listMethods(challenge);
    const [chosen, setChosenMethod] = useState<Method>();
    const [text, setCodeText] = useState("");
    const method: Method | undefined = chosen ?? methods[0];

    async function readAnswer(): Promise<Schema<"SignInAnswer">> {
        if (method === "passkey") {
            // Each answer uses up what the browser signed, so another attempt needs a new challenge.
            const {passkey} = mutation.isError ? await unwrap(api.GET("/sessions/challenge")) : challenge;

            return {passkey: await answerPasskey(passkey ?? {})};
        }

        return method === "code" ? {code: text.replace(/\s/g, "")} : {recoveryCode: text.trim()};
    }

    const mutation = useMutation({
        mutationFn: async () => unwrap(api.POST("/sessions/challenge", {body: await readAnswer()})),
        gcTime: 0,
        onSuccess: onDone,
        onError: () => setCodeText(""),
    });

    if (method === undefined) {
        return (
            <div className="grid gap-4">
                <p>
                    Your account asks for a passkey, which this browser cannot use at this address. Use another
                    browser, or ask an administrator to reset your account.
                </p>
                <Button onClick={onRestart}>Back to sign in</Button>
            </div>
        );
    }

    return (
        <form
            className="grid gap-4"
            onSubmit={event => {
                event.preventDefault();

                mutation.mutate();
            }}
        >
            {method === "passkey" && <p>Your browser will ask for the passkey you added to your account.</p>}
            {method === "code" && (
                <Field label="Code from your authenticator app">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            required
                            code
                            inputMode="numeric"
                            autoComplete="one-time-code"
                            pattern="\s*(\d\s*){6}"
                            title="Six digits"
                            value={text}
                            onChange={event => setCodeText(event.target.value)}
                        />
                    )}
                </Field>
            )}
            {method === "recovery" && (
                <Field label="Recovery code" hint="Each code works once.">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            required
                            code
                            maxLength={64}
                            value={text}
                            onChange={event => setCodeText(event.target.value)}
                        />
                    )}
                </Field>
            )}
            <Refusal error={mutation.error} />
            <Button type="submit" tone="primary" className="h-10! w-full" busy={mutation.isPending}>
                {method === "passkey" ? "Continue with passkey" : "Continue"}
            </Button>
            <div className="mt-2 grid justify-items-start gap-1 border-t border-rule pt-4">
                {methods.filter(other => other !== method).map(other => (
                    <Button
                        key={other}
                        tone="quiet"
                        className="-ml-3"
                        onClick={() => {
                            setChosenMethod(other);
                            setCodeText("");

                            mutation.reset();
                        }}
                    >
                        {METHODS[other]}
                    </Button>
                ))}
                <Button tone="quiet" className="-ml-3" onClick={onRestart}>Start over</Button>
            </div>
        </form>
    );
}
