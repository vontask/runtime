import {useMutation} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, settle} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";
import {Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

export function AccountPanel(): ReactElement {
    const {principal} = useWorkspace();
    const [current, setCurrentPassword] = useState("");
    const [next, setNewPassword] = useState("");
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => settle(api.PUT("/me/password", {body: {currentPassword: current, newPassword: next}})),
        onSuccess: () => {
            setCurrentPassword("");
            setNewPassword("");

            announce("Password changed. Your other sessions were signed out");
        },
    });

    return (
        <Section title="Change password" note={principal.user?.email}>
            <form
                className="mt-4 grid max-w-md gap-4"
                onSubmit={event => {
                    event.preventDefault();

                    mutation.mutate();
                }}
            >
                <input type="hidden" autoComplete="username" value={principal.user?.email ?? ""} readOnly />
                <Field label="Current password">
                    {links => (
                        <Input
                            {...links}
                            type="password"
                            autoComplete="current-password"
                            value={current}
                            onChange={event => setCurrentPassword(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="New password" hint="At least 12 characters. Changing it signs out your other sessions.">
                    {links => (
                        <Input
                            {...links}
                            type="password"
                            autoComplete="new-password"
                            value={next}
                            onChange={event => setNewPassword(event.target.value)}
                        />
                    )}
                </Field>
                <Refusal error={mutation.error} />
                <div>
                    <Button
                        type="submit"
                        tone="primary"
                        busy={mutation.isPending}
                        disabled={current === "" || next.length < 12}
                    >
                        Change password
                    </Button>
                </div>
            </form>
        </Section>
    );
}
