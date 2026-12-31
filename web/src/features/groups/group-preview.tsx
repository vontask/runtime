import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {Callout, Failure, Pending} from "@/ui/notice";

import {countNoun, describeEffects} from "./group-text";

interface PreviewProps {
    readonly query: {
        readonly data: Schema<"GroupPreview"> | undefined;
        readonly error: Error | null;
        readonly refetch: () => unknown;
    };
}

/** Which instances would join or leave, and whose access that would change. Nothing has happened yet. */
export function GroupPreview({query}: PreviewProps): ReactElement {
    const {data, error, refetch} = query;

    if (error !== null) {
        return <Failure error={error} subject="what would change" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending rows={2} label="Working out what would change" />;
    }

    const {groups, grants, hiddenGrants, incomplete} = data;

    return (
        <section aria-label="What would change" className="grid gap-3">
            {groups.length > 0 && (
                <div>
                    <h3 className="font-medium">Members</h3>
                    <ul className="mt-1 border-t border-rule">
                        {groups.map(({group, joining, leaving}) => (
                            <li key={group.id} className="border-b border-rule py-1.5">
                                {joining.length > 0 && (
                                    <MemberChange verb="join" name={group.name} instances={joining} />
                                )}
                                {leaving.length > 0 && (
                                    <MemberChange verb="leave" name={group.name} instances={leaving} />
                                )}
                            </li>
                        ))}
                    </ul>
                </div>
            )}
            <div>
                <h3 className="font-medium">Access</h3>
                {grants.length === 0 && hiddenGrants === 0
                    ? <p className="text-ink-soft">Nobody gains or loses access.</p>
                    : (
                        <ul className="mt-1 border-t border-rule">
                            {grants.map(grant => (
                                <li key={grant.grantId} className="border-b border-rule py-1.5">
                                    <span className="font-medium">{grant.subject.name}</span>{" "}
                                    <span className="text-ink-soft">
                                        {new Intl.ListFormat("en-AU").format(describeEffects(grant))}, through the
                                        grant on {grant.scope.kind === "root" ? "the workspace" : grant.scope.name}
                                    </span>
                                </li>
                            ))}
                            {hiddenGrants > 0 && (
                                <li className="border-b border-rule py-1.5 text-ink-soft">
                                    Also {countNoun(hiddenGrants, "grant")} that you cannot see
                                </li>
                            )}
                        </ul>
                    )}
            </div>
            {incomplete && (
                <Callout tone="warning">This also concerns instances that you cannot see. They are not listed.</Callout>
            )}
        </section>
    );
}

interface ChangeProps {
    readonly verb: "join" | "leave";
    readonly name: string;
    readonly instances: readonly Schema<"InstanceSummary">[];
}

const SHOWN = 100;

function MemberChange({verb, name, instances}: ChangeProps): ReactElement {
    const {length} = instances;

    return (
        <details>
            <summary className="cursor-pointer">
                {countNoun(length, "instance")} {length === 1 ? `${verb}s` : verb} {name}
            </summary>
            <ul className="mt-1 max-h-40 overflow-y-auto pl-4 font-mono text-code text-ink-soft">
                {instances.slice(0, SHOWN).map(({instanceId, name: label}) => <li key={instanceId}>{label}</li>)}
                {length > SHOWN && <li className="font-sans">and {countNoun(length - SHOWN, "other")}</li>}
            </ul>
        </details>
    );
}
