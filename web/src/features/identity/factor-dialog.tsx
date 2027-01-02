import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useMemo, useState} from "react";
import type {ReactElement} from "react";
import {encode} from "uqr";

import {api, unwrap, type Schema} from "@/api/client";
import {securityQuery} from "@/api/queries";
import {Snippet} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {useToast} from "@/ui/toast";

import {CodeList} from "./code-list";
import {createPasskey, supportsPasskeys} from "./passkey";

type Setup = Schema<"SecondFactorSetup">;

interface DialogProps {
    readonly kind: Schema<"SecondFactorKind">;
    readonly onClose: () => void;
}

/** Adds an authenticator app or a passkey. The first one also brings recovery codes. */
export function FactorDialog({kind, onClose}: DialogProps): ReactElement {
    const passkey: boolean = kind === "passkey";
    const [name, setFactorName] = useState(passkey ? "" : "Authenticator app");
    const [code, setAppCode] = useState("");
    const client = useQueryClient();
    const announce = useToast();
    const supported: boolean = !passkey || supportsPasskeys();

    async function complete(id: string, answer: Schema<"SecondFactorConfirm">): Promise<readonly string[]> {
        const {codes} = await unwrap(api.POST("/me/second-factors/{factorId}/confirm", {
            params: {path: {factorId: id}},
            body: answer,
        }));

        await client.invalidateQueries({queryKey: securityQuery.queryKey});

        if (codes.length === 0) {
            announce(`${name.trim()} added. Your recovery codes stay the same`);
            onClose();
        }

        return codes;
    }

    // A passkey needs one step: the browser answers as soon as the server has prepared it.
    const preparation = useMutation({
        mutationFn: async (): Promise<{readonly setup: Setup; readonly codes: readonly string[]}> => {
            const setup: Setup = await unwrap(api.POST("/me/second-factors", {body: {kind, name: name.trim()}}));

            return {
                setup,
                codes: passkey ? await complete(setup.id, {passkey: await createPasskey(setup.passkey ?? {})}) : [],
            };
        },
        gcTime: 0,
    });

    const confirmation = useMutation({
        mutationFn: (id: string) => complete(id, {code: code.replace(/\s/g, "")}),
        gcTime: 0,
        onError: () => setAppCode(""),
    });

    const codes: readonly string[] = confirmation.data ?? preparation.data?.codes ?? [];
    const setup: Setup | undefined = preparation.data?.setup;

    if (codes.length > 0) {
        return (
            <Dialog open title="Save your recovery codes" onClose={onClose}>
                <CodeList codes={codes} onDone={onClose} />
            </Dialog>
        );
    }

    if (setup !== undefined && !passkey) {
        return (
            <Dialog open title="Add authenticator app" onClose={onClose}>
                <Form
                    action="Add app"
                    busy={confirmation.isPending}
                    blocked={code.replace(/\s/g, "").length !== 6}
                    error={confirmation.error}
                    onSubmit={() => confirmation.mutate(setup.id)}
                    onCancel={onClose}
                >
                    <p className="text-ink-soft">Scan this with your authenticator app, or enter the key by hand.</p>
                    {setup.uri !== undefined && <QrImage text={setup.uri} />}
                    {setup.secret !== undefined && <Snippet value={setup.secret} label="Copy key" />}
                    <Field label="Code from the app" hint="Six digits. A code works once.">
                        {links => (
                            <Input
                                {...links}
                                autoFocus
                                code
                                inputMode="numeric"
                                autoComplete="one-time-code"
                                value={code}
                                onChange={event => setAppCode(event.target.value)}
                            />
                        )}
                    </Field>
                </Form>
            </Dialog>
        );
    }

    return (
        <Dialog open title={passkey ? "Add passkey" : "Add authenticator app"} onClose={onClose}>
            <Form
                action="Continue"
                busy={preparation.isPending}
                blocked={name.trim() === "" || !supported}
                error={preparation.error}
                onSubmit={() => preparation.mutate()}
                onCancel={onClose}
            >
                {!supported && <p>This browser cannot create passkeys. Use a current version of it, or another one.</p>}
                <Field
                    label="Name"
                    hint={passkey ? "Such as the device or key that holds it." : "Such as the phone it is on."}
                >
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setFactorName(event.target.value)}
                        />
                    )}
                </Field>
                <p className="text-ink-soft">Adding it signs out your other sessions.</p>
            </Form>
        </Dialog>
    );
}

/** Always dark on light, because many scanners cannot read the reverse. */
function QrImage({text}: {readonly text: string}): ReactElement {
    const {size, path} = useMemo(() => {
        const {size: length, data} = encode(text, {border: 2});

        return {
            size: length,
            path: data.flatMap((row, y) => row.flatMap((dark, x) => dark ? [`M${x} ${y}h1v1h-1z`] : [])).join(""),
        };
    }, [text]);

    return (
        <svg
            role="img"
            aria-label="QR code for your authenticator app. The key below holds the same."
            viewBox={`0 0 ${size} ${size}`}
            shapeRendering="crispEdges"
            className="size-44 justify-self-center rounded-sm"
        >
            <path d={`M0 0h${size}v${size}H0z`} fill="#fff" />
            <path d={path} fill="#000" />
        </svg>
    );
}
