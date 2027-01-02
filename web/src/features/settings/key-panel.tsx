import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {keysQuery} from "@/api/queries";
import {DataTable} from "@/ui/data-table";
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
        <Section title="Master keys" note="They encrypt secrets and sign the audit log. Only their IDs are shown.">
            {legacy !== "" && <Callout tone="warning">Not yet recorded against any key: {legacy}.</Callout>}
            <DataTable
                label="Master keys"
                rows={items}
                identify={key => key.keyId}
                describe={key => key.keyId}
                columns={[
                    {
                        key: "key",
                        label: "Key",
                        sort: key => key.keyId,
                        render: key => (
                            <>
                                <code className="font-mono text-code break-all">{key.keyId}</code>
                                {key.activatedAt !== undefined && (
                                    <p className="text-note text-ink-mute">Activated {formatExact(key.activatedAt)}</p>
                                )}
                                {key.retiredAt !== undefined && (
                                    <p className="text-note text-ink-mute">Retired {formatExact(key.retiredAt)}</p>
                                )}
                            </>
                        ),
                    },
                    {
                        key: "state",
                        label: "State",
                        sort: key => STATES[key.state].label,
                        render: key => <Status tone={STATES[key.state].tone}>{STATES[key.state].label}</Status>,
                    },
                    {
                        key: "servers",
                        label: "Servers holding it",
                        render: key => (
                            <>
                                <span className={key.state === "active" && key.replicas < replicas ? "text-warn" : ""}>
                                    {key.replicas} of {replicas}
                                </span>
                                {!key.held && (
                                    <p className="text-note text-ink-mute">Not held by the server answering</p>
                                )}
                            </>
                        ),
                    },
                    {key: "needed", label: "Still needed by", render: key => describeUsage(key.usage) || "Nothing"},
                ]}
            />
            <p className="mt-3 max-w-2xl text-ink-soft">
                To change the key, add the new one to every server's key file, then run
                {" "}
                <code className="font-mono text-code">runtime master-key activate</code> with its ID and a reason. Remove
                the old key once it shows as Retired, and keep a copy while you keep database backups made before then.
            </p>
        </Section>
    );
}
