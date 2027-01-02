import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {siblingsQuery} from "@/api/queries";
import {refreshResources} from "@/api/refresh";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {SecretField} from "@/features/secrets/secret-field";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Choice, Field, Input, Select, Textarea} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {
    CHOICES,
    identifyKey,
    identifyPlace,
    listPlaces,
    nameCredential,
    writeItems,
    type Credential,
    type CredentialChoice,
} from "./credential-choices";
import {REASON_LIMIT} from "./decision-dialog";
import {explainReason, type LiveChange} from "./loop-text";

type Action = Schema<"LoopCredentialAction">;
type LoopPlace = Schema<"LoopPlace">;
type Verdict = Schema<"LoopCredentialVerdict">;

/** What a decision can have changed besides the live change itself. */
const AFFECTED: ReadonlySet<string> = new Set([
    "loop", "policy", "proposal", "draft", "revision", "secret", "scope", "audit",
]);

interface DialogProps {
    readonly change: LiveChange;
    /** The content that the viewer saw when the dialog opened. */
    readonly digest: string;
    readonly choice: CredentialChoice;
    readonly credentials: readonly Credential[];
    readonly onClose: () => void;
}

/** Says what accepted decisions led to, in the few words of a toast. */
function summarise(verdicts: readonly Verdict[]): string {
    if (verdicts.some(({state}) => state === "waiting")) {
        return "Decision stored, waiting for the machine";
    }

    if (verdicts.some(({proposalId}) => proposalId !== undefined)) {
        return "Change request opened";
    }

    const revision: number | undefined = verdicts.find(verdict => verdict.revision !== undefined)?.revision;

    return revision === undefined ? "Decision carried out" : `Published as r${revision}`;
}

/** Takes one decision about credentials that stayed on a machine. It never shows or asks for a value. */
export function CredentialDialog({change, digest, choice, credentials, onClose}: DialogProps): ReactElement {
    const {id, can, findScope, findEnvironment} = useWorkspace();
    const {applicationId, environmentId, path, form} = change;
    const [first] = credentials;
    const single: Credential | undefined = credentials.length === 1 ? first : undefined;
    const placed: boolean = choice === "adopt" || choice === "except";
    const limit: string | undefined = choice === "except" ? environmentId : first?.place?.environmentId;
    const places: readonly LoopPlace[] = placed ? listPlaces(findScope(applicationId), limit, choice, can) : [];
    const publishable: boolean = choice === "except" || can("config.publish", {scopeId: applicationId, environmentId});
    const [action, setAction] = useState<Action>(publishable ? "publish" : "propose");
    const [reason, setReasonText] = useState("");
    const [name, setVariableName] = useState(single?.name ?? "");
    const [secretId, setSecretId] = useState("");
    const [agreed, setAgreed] = useState<string>();
    const [everywhere, setEverywhere] = useState(true);

    const [position, setPosition] = useState(() => {
        const usual: string = identifyPlace(
            (choice === "adopt" ? first?.place : undefined) ?? {scopeId: applicationId, environmentId},
        );

        const initial: LoopPlace | undefined = places.find(place => identifyPlace(place) === usual) ?? places[0];

        return initial === undefined ? "" : identifyPlace(initial);
    });

    const client = useQueryClient();
    const announce = useToast();
    const siblings = useQuery({...siblingsQuery(id, change), enabled: choice !== "except"});

    // An exception covers every instance by itself. Withheld files cannot be compared with each other.
    const peers: readonly LiveChange[] = choice === "except" || form === "withheld"
        ? []
        : (siblings.data ?? []).filter(item => item.id !== change.id && item.form === form && item.digest === digest);

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/loop/credentials/decisions", {
            params: {path: {workspaceId: id}},
            body: {
                action,
                reason: reason.trim(),
                items: writeItems(
                    credentials,
                    [change.id, ...(everywhere ? peers.map(peer => peer.id) : [])],
                    digest,
                    {choice, name, place: places.find(place => identifyPlace(place) === position), secretId, agreed},
                ),
            },
        })),
        onSuccess: ({items}) => {
            if (items.every(({accepted}) => accepted)) {
                announce(summarise(items));

                onClose();
            }
        },
        onSettled: () => refreshResources(client, id, resource => AFFECTED.has(resource)),
    });

    function describePosition({scopeId, environmentId: limitId}: LoopPlace): string {
        const node = findScope(scopeId);
        const where: string = node?.parent === undefined ? "The whole workspace" : node.scope.name;

        return limitId === undefined
            ? `${where} in all environments`
            : `${where} in ${findEnvironment(limitId)?.name ?? "this environment"}`;
    }

    const {label, title, effect} = CHOICES[choice];
    const unconfirmed: boolean = choice === "rotate" && single?.confirmation !== agreed;

    const blocked: boolean = reason.trim() === ""
        || (choice === "map" && secretId === "")
        || (placed && position === "")
        || unconfirmed;

    return (
        <Dialog
            open
            title={title}
            summary={(
                <span className="font-mono text-code break-all">
                    {path}
                    {credentials.map(credential => (
                        <span key={identifyKey(credential.key)} className="block">{nameCredential(credential)}</span>
                    ))}
                </span>
            )}
            onClose={onClose}
        >
            <Form
                action={action === "propose" ? "Ask for approval" : label}
                busy={mutation.isPending}
                blocked={blocked}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>{effect}</p>
                {choice === "map" && (
                    <>
                        <SecretField
                            label="Secret"
                            hint="Lists the secrets that reach this application and that you may use."
                            node={findScope(applicationId)}
                            environmentId={first?.place?.environmentId}
                            value={secretId}
                            onChange={setSecretId}
                        />
                        <Callout tone="warning">
                            With the next deployment, the value of this secret replaces the one on the machine. Runtime
                            does not say whether the two differ, so make sure that you choose the right secret.
                        </Callout>
                    </>
                )}
                {choice === "rotate" && single !== undefined && (
                    <RotationReach credential={single} agreed={!unconfirmed} onAgree={setAgreed} />
                )}
                {choice === "except" && (
                    <Callout tone="warning">
                        The value leaves the machine with its next report, and everyone who reads the
                        configuration can read it.
                    </Callout>
                )}
                {(choice === "adopt" || choice === "map") && single !== undefined && (
                    <Field
                        label="Name"
                        hint={choice === "adopt"
                            ? "For the secret and for the variable that refers to it."
                            : "For the variable that refers to the secret."}
                    >
                        {links => (
                            <Input
                                {...links}
                                code
                                maxLength={255}
                                value={name}
                                onChange={event => setVariableName(event.target.value)}
                            />
                        )}
                    </Field>
                )}
                {placed && (
                    <Field
                        label="Where it applies"
                        hint={choice === "adopt"
                            ? "Everything beneath this place can refer to the secret."
                            : "The same key of the same file counts as ordinary everywhere beneath this place."}
                    >
                        {links => (
                            <Select {...links} value={position} onChange={event => setPosition(event.target.value)}>
                                {places.map(place => (
                                    <option key={identifyPlace(place)} value={identifyPlace(place)}>
                                        {describePosition(place)}
                                    </option>
                                ))}
                            </Select>
                        )}
                    </Field>
                )}
                {peers.length > 0 && (
                    <Checkbox
                        label={`Decide the same for ${countNoun(peers.length, "other instance")}`}
                        note={`The file changed in the same way on ${peers.map(peer => peer.instanceName).join(", ")}.`}
                        checked={everywhere}
                        onChange={setEverywhere}
                    />
                )}
                <Field label="Reason" hint="Appears in the activity log, so do not enter the value.">
                    {links => (
                        <Textarea
                            {...links}
                            rows={2}
                            maxLength={REASON_LIMIT}
                            value={reason}
                            onChange={event => setReasonText(event.target.value)}
                        />
                    )}
                </Field>
                {publishable && (
                    <div>
                        <Choice
                            label="When it takes effect"
                            value={action}
                            options={[
                                {value: "publish", label: choice === "except" ? "Add now" : "Publish now"},
                                {value: "propose", label: "Ask for approval"},
                            ]}
                            onChange={setAction}
                        />
                    </div>
                )}
                {choice !== "except" && (
                    <p className="text-note text-ink-mute">
                        Whatever else changed in the file becomes part of the same{" "}
                        {action === "publish" ? "revision" : "change request"}.
                    </p>
                )}
                <RefusedList change={change} peers={peers} verdicts={mutation.data?.items ?? []} />
            </Form>
        </Dialog>
    );
}

interface ReachProps {
    readonly credential: Credential;
    readonly agreed: boolean;
    readonly onAgree: (confirmation: string | undefined) => void;
}

/** Lists what else a new version reaches. An agreement ends as soon as that changes. */
function RotationReach({credential, agreed, onAgree}: ReachProps): ReactElement {
    const {findEnvironment} = useWorkspace();
    const {secret, uses = [], hiddenUses, confirmation} = credential;

    return (
        <>
            {secret !== undefined && (
                <p>
                    The configuration refers to{" "}
                    <span className="font-mono text-code break-all">{`\${${secret.variable}}`}</span>
                    {secret.name !== undefined && (
                        <>, which holds the secret <span className="font-medium break-words">{secret.name}</span></>
                    )}.
                </p>
            )}
            {confirmation !== undefined && (
                <>
                    <Callout tone="warning">
                        <p className="font-semibold">This secret is used elsewhere as well</p>
                        <p>Everything beneath these places receives the new value with its next deployment.</p>
                        <ul className="mt-2 grid gap-1">
                            {uses.map(({scopeId, environmentId, variable}) => (
                                <li key={`${identifyPlace({scopeId, environmentId})}/${variable}`}>
                                    <ScopeLink scopeId={scopeId} />
                                    {environmentId === undefined
                                        ? " in all environments, "
                                        : ` in ${findEnvironment(environmentId)?.name ?? "a removed environment"}, `}
                                    <span className="font-mono text-code break-all">{variable}</span>
                                </li>
                            ))}
                            {hiddenUses > 0 && (
                                <li>{countNoun(hiddenUses, "further place")} that you may not see</li>
                            )}
                        </ul>
                    </Callout>
                    <Checkbox
                        label="Replace the value in all of these places"
                        checked={agreed}
                        onChange={checked => onAgree(checked ? confirmation : undefined)}
                    />
                </>
            )}
        </>
    );
}

interface RefusedProps {
    readonly change: LiveChange;
    readonly peers: readonly LiveChange[];
    readonly verdicts: readonly Verdict[];
}

/** The server answers each item on its own. Sending everything again changes nothing about what it has accepted. */
function RefusedList({change, peers, verdicts}: RefusedProps): ReactElement | null {
    const refused: readonly Verdict[] = verdicts.filter(({accepted}) => !accepted);
    const accepted: number = verdicts.length - refused.length;
    const names = new Map([change, ...peers].map(item => [item.id, item.instanceName]));

    if (refused.length === 0) {
        return null;
    }

    return (
        <Callout tone="warning">
            <p className="font-semibold">
                {countNoun(refused.length, "decision")} refused{accepted > 0 && `, ${accepted} accepted`}
            </p>
            <ul className="mt-1 grid gap-1">
                {refused.map(({changeId, key, code, message}) => (
                    <li key={`${changeId}/${identifyKey(key)}`}>
                        {verdicts.length > 1 && (
                            <span className="font-medium break-all">
                                {nameCredential({key})} on {names.get(changeId) ?? "another instance"}:{" "}
                            </span>
                        )}
                        {message ?? explainReason(code) ?? "The server refused this."}
                    </li>
                ))}
            </ul>
        </Callout>
    );
}
