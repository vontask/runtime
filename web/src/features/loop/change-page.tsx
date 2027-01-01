import {useQuery} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {entriesQuery, liveChangeQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {useBranding} from "@/features/branding/branding";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {Item, Menu} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status} from "@/ui/status";

import {BinaryChange} from "./change-binary";
import {ConflictSection} from "./change-conflict";
import {ChangeContent} from "./change-content";
import {ChangeFacts, ChangeOutcome, WithheldParts} from "./change-facts";
import {DecisionDialog} from "./decision-dialog";
import {EventLog} from "./event-log";
import {InstanceComparison} from "./instance-comparison";
import {ACTIONS, listActions, type LoopAction} from "./loop-actions";
import {explainState, isBinary, STATES, type LiveChange} from "./loop-text";
import {useOperations} from "./source-values";

export function ChangePage(): ReactElement {
    const {id} = useWorkspace();
    const {changeId = ""} = useParams({strict: false});
    const {data, error, refetch} = useQuery(liveChangeQuery(id, changeId));
    const {applicationName} = useBranding();

    if (error !== null && data === undefined) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <title>{`Live change · ${applicationName}`}</title>
                <Failure error={error} subject="this change" retry={refetch} />
            </div>
        );
    }

    if (data === undefined) {
        return (
            <div className="px-4 pt-7 sm:px-8">
                <title>{`Live change · ${applicationName}`}</title>
                <Pending rows={6} />
            </div>
        );
    }

    return <ChangeReview key={data.id} change={data} />;
}

/** The entry that the change would amend, if the application holds one for exactly this place. */
function findOwn(entries: readonly Schema<"Entry">[], {path, detail}: LiveChange): Schema<"Entry"> | undefined {
    return entries.find(entry => entry.path === path
        && !entry.deleted
        && entry.environmentId === detail?.destination.environmentId
        && (entry.kind === "patch" || entry.kind === "file"));
}

function ChangeReview({change}: {readonly change: LiveChange}): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {applicationId, path, state, detail} = change;
    const [decision, setOpenDecision] = useState<LoopAction>();
    const actions: readonly LoopAction[] = listActions(change, can);
    const {operations, settled} = useOperations(change);
    const entries = useQuery({...entriesQuery(id, applicationId), enabled: operations.length > 0});

    return (
        <Page
            title={path}
            trail={(
                <Link
                    to="/$workspace/loop"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env})}
                    className="hover:text-ink hover:underline"
                >
                    Loop
                </Link>
            )}
            summary={<ChangeSummary change={change} />}
            actions={actions.length > 0 && <ActionBar actions={actions} onChoose={setOpenDecision} />}
        >
            <ChangeOutcome change={change} />
            {state === "conflict" && detail !== undefined && <ConflictSection change={change} />}
            {detail !== undefined && detail.violations.length > 0 && (
                <ViolationSection violations={detail.violations} />
            )}
            <WithheldParts
                change={change}
                onKeep={actions.includes("keep") ? () => setOpenDecision("keep") : undefined}
            />
            {isBinary(change)
                ? <BinaryChange change={change} />
                : (
                    <ChangeContent
                        change={change}
                        own={findOwn(entries.data ?? [], change)}
                        operations={operations}
                        settled={operations.length === 0 || (settled && !entries.isPending)}
                    />
                )}
            <ChangeFacts change={change} />
            <InstanceComparison change={change} />
            <Section title="History">
                <EventLog filter={{changeId: change.id}} label="History of this change" />
            </Section>
            {decision !== undefined && (
                <DecisionDialog changes={[change]} action={decision} onClose={() => setOpenDecision(undefined)} />
            )}
        </Page>
    );
}

function ChangeSummary({change}: {readonly change: LiveChange}): ReactElement {
    const {findEnvironment} = useWorkspace();
    const {applicationId, environmentId, state, instanceName, latestAt, origin} = change;
    const {label, tone} = STATES[state];

    return (
        <>
            <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <Status tone={tone}>{label}</Status>
                <span>
                    <ScopeLink scopeId={applicationId} environmentId={environmentId} />
                    {" in "}
                    {findEnvironment(environmentId)?.name ?? "a removed environment"}
                </span>
                <span>
                    {origin.kind === "session"
                        ? `Edited by ${origin.actor?.name ?? "somebody"} on ${instanceName} `
                        : `Changed directly on ${instanceName} `}
                    <Moment at={latestAt} />
                </span>
            </span>
            <span className="mt-2 block text-ink">{explainState(change)}</span>
        </>
    );
}

interface ActionProps {
    readonly actions: readonly LoopAction[];
    readonly onChoose: (action: LoopAction) => void;
}

/** Offers the first two decisions at once and keeps the others in a menu, which leaves room on a phone. */
function ActionBar({actions, onChoose}: ActionProps): ReactElement {
    const [first, second, ...others] = actions;

    return (
        <>
            {others.length > 0 && (
                <Menu trigger={<Button icon="more" aria-label="Other decisions" />}>
                    {others.map(action => (
                        <Item key={action} icon={ACTIONS[action].icon} onSelect={() => onChoose(action)}>
                            {ACTIONS[action].label}
                        </Item>
                    ))}
                </Menu>
            )}
            {second !== undefined && (
                <Button icon={ACTIONS[second].icon} onClick={() => onChoose(second)}>{ACTIONS[second].label}</Button>
            )}
            {first !== undefined && (
                <Button
                    tone={first === "restore" ? "plain" : "primary"}
                    icon={ACTIONS[first].icon}
                    onClick={() => onChoose(first)}
                >
                    {ACTIONS[first].label}
                </Button>
            )}
        </>
    );
}

interface ViolationProps {
    readonly violations: readonly Schema<"Violation">[];
}

function ViolationSection({violations}: ViolationProps): ReactElement {
    return (
        <Section title="Why it cannot be published">
            <ul className="border-t border-edge">
                {violations.map(({message, path}, index) => (
                    <li key={index} className="border-b border-rule py-2">
                        {message}
                        {path !== undefined && (
                            <span className="block font-mono text-note break-all text-ink-mute">{path}</span>
                        )}
                    </li>
                ))}
            </ul>
        </Section>
    );
}
