import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {liveCredentialsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";

import {
    CHOICES,
    identifyKey,
    listChoices,
    nameCredential,
    type Credential,
    type CredentialChoice,
} from "./credential-choices";
import {CredentialDialog} from "./credential-dialog";
import {CONFIDENCE, explainEvidence} from "./finding-text";
import {explainReason, type LiveChange} from "./loop-text";

const HEURISTIC = "Detection judges by names, formats, and random text, so it can be wrong. Content without a finding "
    + "can still hold a credential.";

interface SectionProps {
    readonly change: LiveChange;
    /** Undefined where the viewer cannot keep the file as it is. */
    readonly onKeep: (() => void) | undefined;
}

interface Decision {
    readonly choice: CredentialChoice;
    readonly digest: string;
    readonly keys: ReadonlySet<string>;
}

/** The credentials that stayed on the machine, and what the viewer can do about each of them. */
export function CredentialSection({change, onKeep}: SectionProps): ReactElement {
    const workspace = useWorkspace();
    const {data, error, refetch} = useQuery(liveCredentialsQuery(workspace.id, change.id));
    const [decision, setOpenDecision] = useState<Decision>();
    const items: readonly Credential[] = data?.items ?? [];
    const kinds = new Map((change.findings ?? []).map(({key = [], kind}) => [identifyKey(key), kind]));
    const options = items.map(credential => ({credential, choices: listChoices(credential, change, workspace)}));
    const chosen: readonly Credential[] = items.filter(({key}) => decision?.keys.has(identifyKey(key)) === true);

    const adoptable: readonly Credential[] = options
        .filter(({choices}) => choices.includes("adopt"))
        .map(({credential}) => credential);

    function decide(choice: CredentialChoice, credentials: readonly Credential[]): void {
        if (data !== undefined) {
            const keys: ReadonlySet<string> = new Set(credentials.map(({key}) => identifyKey(key)));

            setOpenDecision({choice, digest: data.digest, keys});
        }
    }

    return (
        <Section title="Credentials that stayed on the machine" note={HEURISTIC}>
            {error !== null && data === undefined && (
                <Failure error={error} subject="these credentials" retry={refetch} />
            )}
            {data === undefined && error === null && <Pending rows={2} />}
            {items.length > 0 && (
                <ul className="border-t border-edge">
                    {options.map(({credential, choices}, index) => (
                        <CredentialRow
                            key={index}
                            credential={credential}
                            kind={kinds.get(identifyKey(credential.key))}
                            choices={choices}
                            onChoose={choice => decide(choice, [credential])}
                        />
                    ))}
                </ul>
            )}
            {(onKeep !== undefined || adoptable.length > 1) && (
                <div className="mt-3 flex flex-wrap gap-2">
                    {adoptable.length > 1 && (
                        <Button small onClick={() => decide("adopt", adoptable)}>
                            Store all {adoptable.length} as secrets
                        </Button>
                    )}
                    {onKeep !== undefined && <Button small icon="lock" onClick={onKeep}>Keep protected</Button>}
                </div>
            )}
            {decision !== undefined && chosen.length > 0 && (
                <CredentialDialog
                    change={change}
                    digest={decision.digest}
                    choice={decision.choice}
                    credentials={chosen}
                    onClose={() => setOpenDecision(undefined)}
                />
            )}
        </Section>
    );
}

interface RowProps {
    readonly credential: Credential;
    readonly kind: string | undefined;
    readonly choices: readonly CredentialChoice[];
    readonly onChoose: (choice: CredentialChoice) => void;
}

function CredentialRow({credential, kind, choices, onChoose}: RowProps): ReactElement {
    const {key, reason, confidence, code, message, secret, latest} = credential;
    const place: string = nameCredential(credential);
    const changed: boolean = reason === "secret_changed";

    return (
        <li className="grid gap-y-2 border-b border-rule py-3">
            <div className="min-w-0">
                <span className="flex flex-wrap items-baseline gap-x-4">
                    <span className={key.length > 0 ? "font-mono text-code break-all" : "font-medium"}>{place}</span>
                    {!changed && confidence !== undefined && (
                        <Status tone={CONFIDENCE[confidence].tone}>{CONFIDENCE[confidence].label}</Status>
                    )}
                </span>
                <span className="block text-note text-ink-soft">
                    {changed ? explainReason(reason) : explainEvidence(kind ?? "unknown")}
                    {secret !== undefined && (
                        <>
                            {" "}The configuration refers to{" "}
                            <span className="font-mono break-words">{`\${${secret.variable}}`}</span> here.
                        </>
                    )}
                    {code !== undefined && latest?.state !== "waiting" && ` ${message ?? explainReason(code) ?? ""}`}
                </span>
                {latest !== undefined && <LatestDecision latest={latest} />}
            </div>
            {choices.length > 0 && (
                <div className="flex flex-wrap gap-2">
                    {choices.map(choice => (
                        <Button
                            key={choice}
                            small
                            aria-label={`${CHOICES[choice].label}: ${place}`}
                            onClick={() => onChoose(choice)}
                        >
                            {CHOICES[choice].label}
                        </Button>
                    ))}
                </div>
            )}
        </li>
    );
}

interface StateText {
    readonly label: string;
    readonly tone: StatusTone;
}

const STATES: Readonly<Record<Schema<"LoopCredentialState">, StateText>> = {
    waiting: {label: "Waiting for the machine", tone: "moving"},
    done: {label: "Carried out", tone: "settled"},
    refused: {label: "Not carried out", tone: "warning"},
};

function LatestDecision({latest}: {readonly latest: Schema<"LoopCredentialOutcome">}): ReactElement {
    const {slug} = useWorkspace();
    const {decision, state, author, decidedAt, code, message, proposalId} = latest;
    const {label, tone} = STATES[state];

    return (
        <span className="mt-1 flex flex-wrap items-baseline gap-x-3 text-note text-ink-soft">
            <Status tone={tone}>{label}</Status>
            <span>
                {CHOICES[decision].label}, decided by {author.name} <Moment at={decidedAt} />.
                {state === "refused" && ` ${message ?? explainReason(code) ?? ""}`}
            </span>
            {proposalId !== undefined && (
                <Link
                    to="/$workspace/proposals/$proposalId"
                    params={{workspace: slug, proposalId}}
                    className="underline decoration-edge underline-offset-3"
                >
                    Open the change request
                </Link>
            )}
        </span>
    );
}
