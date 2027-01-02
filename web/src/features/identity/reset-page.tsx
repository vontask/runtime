import {useMutation} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle} from "@/api/client";
import {Button, buttonClass} from "@/ui/button";
import {Field, Input} from "@/ui/field";
import {Refusal} from "@/ui/notice";

import {Frame} from "./frame";

/** Sets a new password with a code that an administrator issued. */
export function ResetPage(): ReactElement {
    const [code, setResetCode] = useState("");
    const [password, setPasswordText] = useState("");

    const mutation = useMutation({
        mutationFn: () => settle(api.POST("/account-resets/complete", {body: {code: code.trim(), password}})),
        gcTime: 0,
    });

    if (mutation.isSuccess) {
        return (
            <Frame title="Password changed" summary="Every earlier session of your account has ended.">
                <Link to="/sign-in" className={`${buttonClass("primary")} h-10! w-full`}>Sign in</Link>
            </Frame>
        );
    }

    return (
        <Frame title="Reset your account" summary="Enter the code from your administrator and choose a new password.">
            <form
                className="grid gap-4"
                onSubmit={event => {
                    event.preventDefault();

                    mutation.mutate();
                }}
            >
                <Field label="Reset code">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            required
                            code
                            maxLength={200}
                            value={code}
                            onChange={event => setResetCode(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="New password" hint="At least 12 characters.">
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
                    Change password
                </Button>
                <Link to="/sign-in" className={buttonClass("quiet")}>Back to sign in</Link>
            </form>
        </Frame>
    );
}
