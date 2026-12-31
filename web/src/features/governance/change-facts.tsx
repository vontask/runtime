import type {ReactElement, ReactNode} from "react";

import type {Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {ROLES} from "@/features/settings/roles";

import type {Directory} from "./change-text";
import {PolicyPlace} from "./policy-place";
import {describeSettings, type PersonNames} from "./policy-text";

interface FactProps {
    readonly label: string;
    readonly children: ReactNode;
}

function Fact({label, children}: FactProps): ReactElement {
    return (
        <div className="grid gap-x-6 border-b border-rule py-2.5 sm:grid-cols-[10rem_minmax(0,1fr)]">
            <dt className="text-ink-mute">{label}</dt>
            <dd className="min-w-0 break-words first-letter:uppercase">{children}</dd>
        </div>
    );
}

interface FactsProps {
    readonly change: Schema<"ProposalChange">;
    readonly directory: Directory & {readonly names: PersonNames};
    /** Whether the change is still to come. Afterwards the present state is no longer what it would replace. */
    readonly open: boolean;
}

/** What an administrative change would do, beside what holds now where that is known. */
export function ChangeFacts({change, directory, open}: FactsProps): ReactElement | null {
    const {findEnvironment, findScope} = useWorkspace();
    const {action, resourceId, policy, update, grant, parentId, retention} = change;
    const {names, nameScope, nameContainer, nameSubject, findPolicy, findGrant} = directory;
    const held: Schema<"Policy"> | undefined = policy === undefined ? findPolicy(resourceId) : undefined;
    const access: Schema<"GrantCreate"> | Schema<"Grant"> | undefined = grant ?? findGrant(resourceId);

    if (action === "policy.create" && policy !== undefined) {
        return (
            <dl className="border-t border-edge">
                <Fact label="Covers"><PolicyPlace policy={policy} /></Fact>
                <Fact label="Asks for">{describeSettings(policy.settings, policy.kind, names)}</Fact>
                <Fact label="Mandatory">{policy.settings.mandatory ? "Yes, for everything below" : "No"}</Fact>
            </dl>
        );
    }

    if (action.startsWith("policy.") && held !== undefined) {
        return (
            <dl className="border-t border-edge">
                <Fact label="Covers"><PolicyPlace policy={held} /></Fact>
                {open && (
                    <Fact label="Asks for now">
                        {describeSettings(held.settings, held.kind, names)}
                        {held.settings.mandatory && " Mandatory for everything below."}
                    </Fact>
                )}
                {update !== undefined && (
                    <Fact label={open ? "Would ask for" : "Asked for"}>
                        {describeSettings(update.settings, held.kind, names)}
                        {update.settings.mandatory && " Mandatory for everything below."}
                    </Fact>
                )}
            </dl>
        );
    }

    if (action.startsWith("grant.") && access !== undefined) {
        const environment: string | undefined = findEnvironment(access.environmentId)?.name;
        const subject: string | undefined = "subject" in access ? access.subject.name : nameSubject(access.subjectId);

        return (
            <dl className="border-t border-edge">
                <Fact label="Who">{subject ?? <code className="font-mono text-code">{resourceId}</code>}</Fact>
                <Fact label="Role">
                    {ROLES[access.role].label}
                    <span className="block text-note text-ink-mute">{ROLES[access.role].detail}</span>
                </Fact>
                <Fact label="Where">
                    {nameScope(access.scopeId) ?? "A scope you cannot see"}
                    {access.environmentId !== undefined && `, ${environment ?? "one environment"} only`}
                </Fact>
            </dl>
        );
    }

    if (action === "scope.move") {
        const parent = resourceId === undefined ? undefined : findScope(resourceId)?.parent?.scope.id;

        return (
            <dl className="border-t border-edge">
                {open && <Fact label="Inside now">{nameContainer(parent) ?? "A scope you cannot see"}</Fact>}
                <Fact label={open ? "Would be inside" : "Moved into"}>
                    {nameContainer(parentId) ?? "A scope you cannot see"}
                </Fact>
            </dl>
        );
    }

    if (action === "retention.update" && retention?.days !== undefined) {
        return <p className="text-ink-soft">Older records are removed for good. An export keeps them elsewhere.</p>;
    }

    return null;
}
