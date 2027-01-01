import {Link} from "@tanstack/react-router";
import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {useDirectory} from "@/features/governance/directory";
import {PolicyPlace} from "@/features/governance/policy-place";
import {ReleaseName} from "@/features/releases/release-name";
import {Moment} from "@/ui/moment";
import {Callout} from "@/ui/notice";
import {Section} from "@/ui/page";

import {KeyName} from "./change-content";
import {FindingList} from "./finding-list";
import type {Finding} from "./finding-text";
import {DRIFTS, explainReason, MODES, type LiveChange} from "./loop-text";

interface ChangeProps {
    readonly change: LiveChange;
}

const LINK = "font-medium text-ink underline underline-offset-3";

/** Leads to whatever the change has become part of, and says what still happens by itself. */
export function ChangeOutcome({change}: ChangeProps): ReactElement | null {
    const {slug} = useWorkspace();
    const {applicationId, state, reason, proposalId, revision, decidedBy, decidedAt, dueAt, action} = change;

    const lines: readonly ReactNode[] = [
        reason === "suspended" && (
            <Link
                to="/$workspace/loop/$view"
                params={{workspace: slug, view: "applications"}}
                search={previous => ({env: previous.env, scope: applicationId})}
                className={LINK}
            >
                See what went missing
            </Link>
        ),
        proposalId !== undefined && (
            <Link to="/$workspace/proposals/$proposalId" params={{workspace: slug, proposalId}} className={LINK}>
                Open the proposal
            </Link>
        ),
        revision !== undefined && (
            <>
                Published in{" "}
                <Link
                    to="/$workspace/revisions/$number"
                    params={{workspace: slug, number: String(revision)}}
                    className={`${LINK} font-mono text-code`}
                >
                    r{revision}
                </Link>
            </>
        ),
        decidedBy !== undefined && decidedAt !== undefined && (
            <>Decided by {decidedBy.name} <Moment at={decidedAt} /></>
        ),
        dueAt !== undefined && state !== "restored" && (
            <>
                Unless somebody decides before, {action === "restore"
                    ? "the agent puts the published content back"
                    : "Loop raises an alert"}{" "}
                <Moment at={dueAt} />
            </>
        ),
    ].filter(Boolean);

    if (lines.length === 0) {
        return null;
    }

    return (
        <div className="mb-8">
            <Callout>
                <ul className="flex flex-wrap gap-x-6 gap-y-1">
                    {lines.map((line, index) => <li key={index}>{line}</li>)}
                </ul>
            </Callout>
        </div>
    );
}

const HEURISTIC = "Detection judges by names, formats, and random text, so it can be wrong. Content without a finding "
    + "can still hold a credential.";

interface WithheldProps extends ChangeProps {
    /** Undefined where the reader cannot keep the file as it is. */
    readonly onKeep: (() => void) | undefined;
}

export function WithheldParts({change, onKeep}: WithheldProps): ReactElement | null {
    const {applicationId, environmentId, path, withheld = [], findings = []} = change;
    const file = {applicationId, environmentId, path};
    const credentials: readonly Finding[] = listCredentials(withheld, findings);
    const others = withheld.filter(({reason}) => reason !== "credential");

    return (
        <>
            {credentials.length > 0 && (
                <Section title="Credentials that stayed on the machine" note={HEURISTIC}>
                    <FindingList findings={credentials} file={file} onKeep={onKeep} />
                </Section>
            )}
            {others.length > 0 && <OtherParts parts={others} />}
        </>
    );
}

/** An older agent withholds a credential without saying what gave it away. */
function listCredentials(
    withheld: readonly Schema<"LoopWithheldPart">[],
    findings: readonly Finding[],
): readonly Finding[] {
    const known: ReadonlySet<string> = new Set(findings.map(({key = []}) => key.join("\0")));

    return [
        ...findings,
        ...withheld
            .filter(({reason, key}) => reason === "credential" && !known.has(key.join("\0")))
            .map(({key}): Finding => ({kind: "unknown", confidence: "likely", key})),
    ];
}

function OtherParts({parts}: {readonly parts: readonly Schema<"LoopWithheldPart">[]}): ReactElement {
    return (
        <Section
            title="What stayed on the machine"
            note="The agent did not send these parts, so they can neither be read nor published here."
        >
            <ul className="border-t border-edge">
                {parts.map(({reason, key}) => (
                    <li
                        key={`${reason}/${key.join(".")}`}
                        className="grid gap-x-6 border-b border-rule py-2 sm:grid-cols-[minmax(0,18rem)_minmax(0,1fr)]"
                    >
                        <KeyName name={key.join(".")} />
                        <div className="text-ink-soft">
                            {explainReason(reason) ?? "The policy withholds it."}
                        </div>
                    </li>
                ))}
            </ul>
        </Section>
    );
}

interface FactProps {
    readonly label: string;
    readonly children: ReactNode;
}

export function FactRow({label, children}: FactProps): ReactElement {
    return (
        <div className="grid gap-x-6 border-b border-rule py-2 sm:grid-cols-[minmax(0,18rem)_minmax(0,1fr)]">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="min-w-0 break-words">{children}</dd>
        </div>
    );
}

/** Where the change would be written, and the policy and release that it was judged by. */
export function ChangeFacts({change}: ChangeProps): ReactElement {
    const {slug, findEnvironment} = useWorkspace();
    const {findPolicy} = useDirectory();
    const {applicationId, path, releaseId, policy: {policyId, version, mode, drift}, count, firstAt, detail} = change;
    const policy = policyId === undefined ? undefined : findPolicy(policyId);
    const environment = findEnvironment(detail?.destination.environmentId);

    return (
        <Section title="Where it belongs">
            <dl className="border-t border-edge">
                {detail !== undefined && (
                    <FactRow label="Would be written to">
                        <Link
                            to="/$workspace/scopes/$scopeId/$view"
                            params={{workspace: slug, scopeId: applicationId, view: "configuration"}}
                            search={previous => ({env: environment?.slug ?? previous.env, item: `file:${path}`})}
                            className="font-medium underline decoration-edge underline-offset-3"
                        >
                            The application’s own configuration
                        </Link>
                        {environment === undefined ? " for every environment" : ` in ${environment.name}`}
                    </FactRow>
                )}
                <FactRow label="Compared with"><ReleaseName releaseId={releaseId} /></FactRow>
                <FactRow label="Edits since the file last matched">
                    {count === 1 ? "One," : `${count}, the first`} <Moment at={firstAt} />
                </FactRow>
                <FactRow label="Policy">
                    {policy === undefined ? "A policy that is gone or hidden" : <PolicyPlace policy={policy} />}
                    {version !== undefined && <span className="text-ink-mute"> v{version}</span>}
                    <span className="block text-ink-soft">
                        {MODES[mode].detail}
                        {mode !== "disabled" && mode !== "authoritative" && ` ${DRIFTS[drift].detail}`}
                    </span>
                </FactRow>
            </dl>
        </Section>
    );
}
