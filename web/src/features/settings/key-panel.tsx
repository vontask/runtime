import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {keysQuery} from "@/api/queries";
import {Cell, Ledger} from "@/ui/ledger";
import {formatExact} from "@/ui/moment";
import {Callout, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";

type State = Schema<"MasterKey">["state"];

const ROTATION_PERIOD = 10_000;

const STATES: Readonly<Record<State, {readonly tone: StatusTone; readonly label: string}>> = {
    available: {tone: "idle", label: "Available"},
    active: {tone: "settled", label: "Active"},
    retiring: {tone: "moving", label: "Retiring"},
    retired: {tone: "idle", label: "Retired"},
    abandoned: {tone: "warning", label: "Abandoned"},
};

/** Names what still needs a key. Empty when nothing does. */
export function describeUsage(usage: Schema<"MasterKeyUsage">): string {
    const {secretVersions, credentials, signInSecrets, auditChains} = usage;

    const counts: readonly (readonly [number, string])[] = [
        [secretVersions, "secret version"],
        [credentials, "destination credential"],
        [signInSecrets, "sign-in secret"],
        [auditChains, "audit log"],
    ];

    return counts
        .filter(([total]) => total > 0)
        .map(([total, noun]) => `${total.toLocaleString("en-AU")} ${noun}${total === 1 ? "" : "s"}`)
        .join(", ");
}

/** Master keys and how far a change of key has got. Keys are changed from the command line. */
export function KeyPanel(): ReactElement {
    const {data, error, refetch} = useQuery({
        ...keysQuery,
        refetchInterval: query => query.state.data?.items.some(key => key.state === "retiring") === true
            ? ROTATION_PERIOD
            : false,
    });

    if (error !== null) {
        return <Failure error={error} subject="the encryption keys" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending />;
    }

    const {items, replicas, unassigned} = data;
    const legacy: string = describeUsage(unassigned);

    return (
        <Section
            title="Encryption keys"
            note="The master key encrypts stored secrets and signs the audit log. Runtime reports each key by its ID
                and never returns the key."
        >
            {legacy !== "" && <Callout tone="warning">Not yet recorded against any key: {legacy}.</Callout>}
            <Ledger label="Master keys" columns={["Key", "State", "Servers holding it", "Still needed by"]}>
                {items.map(key => (
                    <tr key={key.keyId}>
                        <Cell>
                            <code className="font-mono text-code break-all">{key.keyId}</code>
                            {key.activatedAt !== undefined && (
                                <p className="text-note text-ink-mute">Activated {formatExact(key.activatedAt)}</p>
                            )}
                            {key.retiredAt !== undefined && (
                                <p className="text-note text-ink-mute">Retired {formatExact(key.retiredAt)}</p>
                            )}
                        </Cell>
                        <Cell label="State">
                            <Status tone={STATES[key.state].tone}>{STATES[key.state].label}</Status>
                        </Cell>
                        <Cell label="Servers">
                            <span className={key.state === "active" && key.replicas < replicas ? "text-warn" : ""}>
                                {key.replicas} of {replicas}
                            </span>
                            {!key.held && <p className="text-note text-ink-mute">Not held by the server answering</p>}
                        </Cell>
                        <Cell label="Needed by">{describeUsage(key.usage) || "Nothing"}</Cell>
                    </tr>
                ))}
            </Ledger>
            <p className="mt-3 max-w-2xl text-ink-soft">
                To change the key, add the new one to every server's key file, then run
                {" "}
                <code className="font-mono text-code">runtime master-key activate</code> with its ID and a reason. The old
                key shows as Retiring while stored data moves to the new one, and as Retired once it can be removed from
                the files. Keep it for as long as you keep a database backup made before then.
            </p>
        </Section>
    );
}
