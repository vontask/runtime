import {useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {instancesQuery, siblingsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Cell, Ledger} from "@/ui/ledger";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";

import type {LiveChange} from "./loop-text";

/** Withheld content is never compared, because nobody but the machine knows it. */
function matchesEdit({form, digest, successor}: LiveChange, other: LiveChange): boolean {
    return form !== "withheld"
        && other.form === form
        && other.digest === digest
        && other.successor?.path === successor?.path
        && other.successor?.digest === successor?.digest;
}

/** How the same file stands on the other instances of the application. */
export function InstanceComparison({change}: {readonly change: LiveChange}): ReactElement {
    const {id, slug} = useWorkspace();
    const {applicationId, environmentId, instanceId} = change;
    const siblings = useQuery(siblingsQuery(id, change));
    const instances = useQuery(instancesQuery(id, {applicationId, environmentId}));
    const error: Error | null = siblings.error ?? instances.error;
    const changes = new Map((siblings.data ?? []).map(item => [item.instanceId, item]));

    function retry(): void {
        void siblings.refetch();
        void instances.refetch();
    }

    if (error !== null) {
        return (
            <Section title="Other instances">
                <Failure error={error} subject="the other instances" retry={retry} />
            </Section>
        );
    }

    if (siblings.data === undefined || instances.data === undefined) {
        return <Section title="Other instances"><Pending rows={2} /></Section>;
    }

    const others = instances.data.filter(instance => instance.id !== instanceId && !instance.desired.removed);

    if (others.length === 0) {
        return (
            <Section title="Other instances">
                <p className="py-2 text-ink-mute">The application has no other instance in this environment.</p>
            </Section>
        );
    }

    return (
        <Section title="Other instances">
            <Ledger label="The same file on other instances" columns={["Instance", "This file", ""]}>
                {others.map(({id: otherId, name}) => {
                    const other: LiveChange | undefined = changes.get(otherId);

                    const agrees: boolean = change.instances?.includes(otherId) === true
                        || (other !== undefined && matchesEdit(change, other));

                    return (
                        <tr key={otherId}>
                            <Cell>
                                <Link
                                    to="/$workspace/instances/$instanceId"
                                    params={{workspace: slug, instanceId: otherId}}
                                    search={previous => ({env: previous.env})}
                                    className="font-mono text-code font-semibold decoration-edge underline-offset-3 hover:underline"
                                >
                                    {name}
                                </Link>
                            </Cell>
                            <Cell label="This file">
                                <AgreementMark agrees={agrees} differs={other !== undefined} />
                            </Cell>
                            <Cell>
                                {other !== undefined && !agrees && (
                                    <Link
                                        to="/$workspace/loop/changes/$changeId"
                                        params={{workspace: slug, changeId: other.id}}
                                        search={previous => ({env: previous.env})}
                                        aria-label={`Open its change on ${name}`}
                                        className="underline decoration-edge underline-offset-3"
                                    >
                                        Open its change
                                    </Link>
                                )}
                            </Cell>
                        </tr>
                    );
                })}
            </Ledger>
        </Section>
    );
}

interface MarkProps {
    readonly agrees: boolean;
    readonly differs: boolean;
}

function AgreementMark({agrees, differs}: MarkProps): ReactElement {
    if (agrees) {
        return <Status tone="settled">Has the same change</Status>;
    }

    return differs
        ? <Status tone="warning">Has a different change</Status>
        : <span className="text-ink-mute">Has no open change</span>;
}
