import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {useDirectory} from "@/features/governance/directory";
import {PolicyPlace} from "@/features/governance/policy-place";
import {Button, buttonClass} from "@/ui/button";
import {Dialog} from "@/ui/dialog";
import {formatExact} from "@/ui/moment";

import {describeAudit, describeOutcome, type AuditRecord} from "./audit-text";
import type {Criteria} from "./criteria";

interface FactProps {
    readonly label: string;
    readonly children: ReactNode;
}

function Fact({label, children}: FactProps): ReactElement {
    return (
        <div className="grid gap-x-4 border-b border-rule py-2 sm:grid-cols-[8rem_minmax(0,1fr)]">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="min-w-0 break-words">{children}</dd>
        </div>
    );
}

interface DialogProps {
    readonly record: AuditRecord;
    readonly onFilter: (criteria: Partial<Criteria>) => void;
    readonly onClose: () => void;
}

export function RecordDialog({record, onFilter, onClose}: DialogProps): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {actor, owner, action, code, scopeId, resourceKind, resourceId, requestId, revision} = record;
    const {policies = [], details = {}} = record;
    const {title, subject, detail} = describeAudit(record);

    return (
        <Dialog open title={title} summary={[subject, detail].filter(Boolean).join(" ") || undefined} onClose={onClose}>
            <div className="overflow-y-auto px-5 pt-1 pb-5">
                <dl className="border-t border-edge">
                    <Fact label="When">{formatExact(record.at)}</Fact>
                    <Fact label="Who">
                        {actor.name}
                        {owner !== undefined && (
                            <span className="text-ink-soft">
                                {actor.kind === "plugin" ? `, called by ${owner.name}` : `, a token of ${owner.name}`}
                            </span>
                        )}
                    </Fact>
                    <Fact label="Action"><code className="font-mono text-code">{action}</code></Fact>
                    <Fact label="Outcome">
                        {describeOutcome(record) ?? "Succeeded"}
                        {code !== undefined && <> <code className="font-mono text-code text-ink-mute">{code}</code></>}
                    </Fact>
                    {scopeId !== undefined && (
                        <Fact label="Where">
                            <ScopeLink scopeId={scopeId} environmentId={record.environmentId} />
                            {record.environmentId !== undefined && (
                                <span className="text-ink-soft"> in {findEnvironment(record.environmentId)?.name}</span>
                            )}
                        </Fact>
                    )}
                    {resourceId !== undefined && (
                        <Fact label="Resource">
                            {resourceKind} <code className="font-mono text-code break-all">{resourceId}</code>
                        </Fact>
                    )}
                    {revision !== undefined && (
                        <Fact label="Revision">{revision}</Fact>
                    )}
                    {policies.length > 0 && (
                        <Fact label="Decided by"><PolicyList policies={policies} /></Fact>
                    )}
                    {requestId !== undefined && (
                        <Fact label="Request"><code className="font-mono text-code break-all">{requestId}</code></Fact>
                    )}
                    {Object.keys(details).length > 0 && (
                        <Fact label="Details">
                            <pre className="font-mono text-code break-words whitespace-pre-wrap">
                                {JSON.stringify(details, null, 2)}
                            </pre>
                        </Fact>
                    )}
                </dl>
                <div className="mt-4 flex flex-wrap gap-2">
                    {resourceKind === "loop_change" && resourceId !== undefined && (
                        <Link
                            to="/$workspace/loop/changes/$changeId"
                            params={{workspace: slug, changeId: resourceId}}
                            className={buttonClass("plain")}
                            onClick={onClose}
                        >
                            Open the live change
                        </Link>
                    )}
                    {resourceId !== undefined && (
                        <Button onClick={() => onFilter({resource: resourceId})}>Everything about this resource</Button>
                    )}
                    {requestId !== undefined && (
                        <Button onClick={() => onFilter({request: requestId})}>Everything in this request</Button>
                    )}
                </div>
            </div>
        </Dialog>
    );
}

/** A policy that has been deleted since can only be counted, because its place is no longer listed. */
function PolicyList({policies}: {readonly policies: NonNullable<AuditRecord["policies"]>}): ReactElement {
    const {findPolicy} = useDirectory();

    return (
        <ul>
            {policies.map(({policyId, version}, index) => {
                const policy = typeof policyId === "string" ? findPolicy(policyId) : undefined;

                return (
                    <li key={index}>
                        {policy === undefined ? "A policy that is gone or hidden" : <PolicyPlace policy={policy} />}
                        {typeof version === "number" && <span className="text-ink-mute"> v{version}</span>}
                    </li>
                );
            })}
        </ul>
    );
}
