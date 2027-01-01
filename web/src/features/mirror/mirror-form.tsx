import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useRef, useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Choice, Field, Input, Textarea} from "@/ui/field";
import {Callout, Refusal} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {keepsCredential, needsKeys, parseAddress, restartsHistory, type Address} from "./mirror-state";

type Mirror = Schema<"Mirror">;
type HostKey = Schema<"MirrorHostKey">;
type Source = "keep" | "generate" | "supply";

interface Scan {
    readonly url: string;
    readonly keys: readonly HostKey[];
}

interface FormProps {
    /** Undefined creates the mirror. */
    readonly mirror: Mirror | undefined;
    readonly onClose: () => void;
}

export function MirrorForm({mirror, onClose}: FormProps): ReactElement {
    const {id, can} = useWorkspace();
    const [url, setUrlText] = useState(mirror?.url ?? "");
    const [branch, setBranchText] = useState(mirror?.branch ?? "main");
    const [source, setSource] = useState<Source>(mirror === undefined ? "generate" : "keep");
    const [username, setUserName] = useState(mirror?.credential?.username ?? "");
    const [token, setTokenText] = useState("");
    const [privateKey, setKeyText] = useState("");
    const [scan, setScan] = useState<Scan>();
    const [compared, setCompared] = useState(false);
    const [rescan, setRescan] = useState(false);
    const [allowed, setAllowed] = useState(mirror?.includeAllowed ?? false);
    const [proposal, setProposal] = useState<Schema<"MirrorUpdate">>();
    const [parted, setParted] = useState(false);
    const pending = useRef<Schema<"MirrorCreate"> | Schema<"MirrorUpdate">>(undefined);
    const client = useQueryClient();
    const announce = useToast();

    const address: Address | undefined = parseAddress(url);
    const keepable: boolean = mirror !== undefined && keepsCredential(mirror, url);
    const chosen: Source = source === "keep" && !keepable ? "generate" : source;
    const needed: boolean = needsKeys(mirror, url) || (rescan && address?.kind === "ssh");
    const scanned: readonly HostKey[] | undefined = scan?.url === url.trim() ? scan.keys : undefined;
    const restarts: boolean = mirror !== undefined && restartsHistory(mirror, url, branch);

    const incomplete: boolean = address === undefined
        || branch.trim() === ""
        || (chosen !== "keep" && address.kind === "https" && token === "")
        || (chosen === "supply" && address.kind === "ssh" && privateKey.trim() === "")
        || (needed && (scanned === undefined || !compared));

    const unchanged: boolean = mirror !== undefined && !restarts && chosen === "keep" && !needed
        && allowed === mirror.includeAllowed;

    const probe = useMutation({
        mutationFn: async (target: string) => ({
            url: target,
            keys: (await unwrap(api.POST("/workspaces/{workspaceId}/mirror/host-keys", {
                params: {path: {workspaceId: id}},
                body: {url: target},
            }))).items,
        }),
        onSuccess: result => {
            setScan(result);
            setCompared(false);
        },
    });

    // The request is handed over through a reference, so that the mutation cache never holds a credential.
    const save = useMutation({
        mutationFn: () => {
            const body = pending.current;

            pending.current = undefined;

            return unwrap(mirror === undefined
                ? api.POST("/workspaces/{workspaceId}/mirror", {
                    params: {path: {workspaceId: id}},
                    body: body as Schema<"MirrorCreate">,
                })
                : api.PATCH("/workspaces/{workspaceId}/mirror", {
                    params: {path: {workspaceId: id}},
                    body: body as Schema<"MirrorUpdate">,
                }));
        },
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id, "mirror"]});

            announce(mirror === undefined ? "Mirror created and disabled" : "Mirror saved");

            onClose();
        },
    });

    function buildCredential(): Schema<"MirrorCredentialInput"> | undefined {
        if (chosen === "keep") {
            return undefined;
        }

        if (address?.kind === "https") {
            return {kind: "token", token, ...(username.trim() === "" ? {} : {username: username.trim()})};
        }

        return {kind: "ssh_key", ...(chosen === "supply" ? {privateKey} : {})};
    }

    function submitForm(): void {
        const credential = buildCredential();
        const keys = needed ? {hostKeys: (scanned ?? []).map(key => key.publicKey)} : {};

        const update: Schema<"MirrorUpdate"> = {
            ...(url.trim() === mirror?.url ? {} : {url: url.trim()}),
            ...(branch.trim() === mirror?.branch ? {} : {branch: branch.trim()}),
            ...(allowed === mirror?.includeAllowed ? {} : {includeAllowed: allowed}),
            ...keys,
        };

        pending.current = mirror === undefined && credential !== undefined
            ? {url: url.trim(), branch: branch.trim(), credential, includeAllowed: allowed, enabled: false, ...keys}
            : {...update, ...(credential === undefined ? {} : {credential})};

        // A proposal never holds a credential, so it covers only the rest of the change.
        setParted(credential !== undefined);
        setProposal(Object.keys(update).length === 0 ? undefined : update);
        setTokenText("");
        setKeyText("");

        save.mutate();
    }

    if (mirror !== undefined && proposal !== undefined && needsApproval(save.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "mirror.update", resourceId: mirror.id, mirror: proposal}}}
                refusal={save.error}
                note={parted
                    ? "The proposal does not hold the credential. Enter it again once the change has been applied."
                    : undefined}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog
            open
            wide
            title={mirror === undefined ? "Set up a Git mirror" : "Change the Git mirror"}
            onClose={onClose}
        >
            <Form
                action={mirror === undefined ? "Create disabled" : "Save changes"}
                busy={save.isPending}
                blocked={incomplete || unchanged}
                error={save.error}
                onSubmit={submitForm}
                onCancel={onClose}
            >
                <Field
                    label="Repository address"
                    hint="An SSH address such as git@github.com:studio/runtime-mirror.git, or an HTTPS address."
                    error={url.trim() !== "" && address === undefined ? "Use an SSH or HTTPS address." : undefined}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            autoFocus
                            autoCapitalize="none"
                            value={url}
                            onChange={event => setUrlText(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Branch" hint="Nothing else may write to this branch, and workspaces never share one.">
                    {links => (
                        <Input
                            {...links}
                            code
                            autoCapitalize="none"
                            maxLength={200}
                            value={branch}
                            onChange={event => setBranchText(event.target.value)}
                        />
                    )}
                </Field>
                {restarts && (
                    <Callout tone="warning">
                        A new address or branch copies the whole history again, starting at the first revision. The
                        earlier branch is left as it is.
                    </Callout>
                )}
                {address !== undefined && (keepable || address.kind === "ssh") && (
                    <Choice<Source>
                        label="Credential"
                        value={chosen}
                        onChange={setSource}
                        options={[
                            ...(keepable ? [{value: "keep" as const, label: "Keep current"}] : []),
                            ...(address.kind === "ssh"
                                ? [
                                    {value: "generate" as const, label: "Generate a deploy key"},
                                    {value: "supply" as const, label: "Paste a private key"},
                                ]
                                : [{value: "generate" as const, label: "Replace token"}]),
                        ]}
                    />
                )}
                {mirror !== undefined && address !== undefined && !keepable && (
                    <p className="text-note text-ink-mute">
                        {mirror.credential === undefined
                            ? "The mirror has no credential for its address. Entering one needs no further approval."
                            : "The stored credential was meant for the current address, so enter one for the new "
                                + "address. If a policy requires approval, the proposal leaves the credential out, and "
                                + "you enter it again once the change has been applied."}
                    </p>
                )}
                {address?.kind === "ssh" && chosen === "generate" && (
                    <p className="text-note text-ink-mute">
                        Runtime generates an Ed25519 key and shows its public half, which you add to the repository as a
                        deploy key with write access. The private half never leaves the installation.
                    </p>
                )}
                {address?.kind === "ssh" && chosen === "supply" && (
                    <Field label="Private key" hint="Unencrypted, in PEM or OpenSSH format. It is never shown again.">
                        {links => (
                            <Textarea
                                {...links}
                                code
                                rows={5}
                                autoComplete="off"
                                value={privateKey}
                                onChange={event => setKeyText(event.target.value)}
                            />
                        )}
                    </Field>
                )}
                {address?.kind === "https" && chosen !== "keep" && (
                    <div className="grid gap-4 sm:grid-cols-2">
                        <Field label="User name" hint="Leave empty for git.">
                            {links => (
                                <Input
                                    {...links}
                                    autoCapitalize="none"
                                    maxLength={200}
                                    value={username}
                                    onChange={event => setUserName(event.target.value)}
                                />
                            )}
                        </Field>
                        <Field label="Access token" hint="Stored encrypted and never shown again.">
                            {links => (
                                <Input
                                    {...links}
                                    type="password"
                                    autoComplete="new-password"
                                    maxLength={8192}
                                    value={token}
                                    onChange={event => setTokenText(event.target.value)}
                                />
                            )}
                        </Field>
                    </div>
                )}
                {address?.kind === "ssh" && !needed && (
                    <Button className="justify-self-start" onClick={() => setRescan(true)}>Replace host keys</Button>
                )}
                {needed && (
                    <fieldset className="grid gap-2">
                        <legend className="mb-1 font-medium">Host keys</legend>
                        <p className="text-note text-ink-mute">
                            Runtime accepts the host only with a key that you have confirmed. Compare each fingerprint
                            with the one that the operator of the host publishes.
                        </p>
                        <Button
                            className="justify-self-start"
                            icon="search"
                            busy={probe.isPending}
                            onClick={() => probe.mutate(url.trim())}
                        >
                            Scan host keys
                        </Button>
                        <Refusal error={probe.error} />
                        {scanned !== undefined && (
                            <>
                                <ul className="rounded-sm bg-sunk px-3 py-2 inset-ring inset-ring-rule">
                                    {scanned.map(key => (
                                        <li key={key.publicKey} className="flex flex-wrap gap-x-3 font-mono text-code">
                                            <span className="text-ink-mute">{key.algorithm}</span>
                                            <span className="break-all">{key.fingerprint}</span>
                                        </li>
                                    ))}
                                </ul>
                                <Checkbox
                                    label="The fingerprints match those that the host publishes"
                                    checked={compared}
                                    onChange={setCompared}
                                />
                            </>
                        )}
                    </fieldset>
                )}
                {(can("secret.declassify") || mirror?.includeAllowed === true) && (
                    <Checkbox
                        label="Include content that somebody allowed despite a detected credential"
                        note="Everyone who can read the repository will be able to read it."
                        checked={allowed}
                        disabled={!can("secret.declassify") && !allowed}
                        onChange={setAllowed}
                    />
                )}
            </Form>
        </Dialog>
    );
}
