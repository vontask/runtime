import {useState} from "react";
import type {ReactElement} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Checkbox, Field, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";

import {ChangeDialog, type GroupChange} from "./change-dialog";
import {countNoun} from "./group-text";

/** What to include. Instances are named one by one, so later ones of their application stay out. */
export type IncludeSubject =
    | {readonly kind: "scope"; readonly node: ScopeNode}
    | {readonly kind: "instances"; readonly items: readonly {readonly id: string; readonly name: string}[]};

/** Groups that could include something. Its home already contains it, and what it contains would form a circle. */
export function listReceivers({tree, can}: Pick<Workspace, "tree" | "can">, node?: ScopeNode): readonly ScopeNode[] {
    return [...tree.nodes.values()].filter(candidate => {
        const {id, kind} = candidate.scope;

        return kind === "group"
            && can("group.manage", {scopeId: id})
            && candidate !== node?.parent
            && (node === undefined || !traceLineage(candidate).includes(node));
    });
}

function nameSubject(subject: IncludeSubject): string {
    if (subject.kind === "scope") {
        return subject.node.scope.name;
    }

    const {items} = subject;
    const [first] = items;

    return items.length === 1 && first !== undefined ? first.name : countNoun(items.length, "instance");
}

function explainSettings(subject: IncludeSubject): string {
    if (subject.kind === "instances") {
        return subject.items.length === 1
            ? "The instance keeps the settings of its application."
            : "The instances keep the settings of their applications.";
    }

    const {scope, parent} = subject.node;

    return parent === undefined || parent.scope.kind === "root"
        ? `${scope.name} stays where it lives and keeps its own.`
        : `${scope.name} goes on living in ${parent.scope.name} and using the settings of that group.`;
}

interface DialogProps {
    readonly subject: IncludeSubject;
    /** The group that was already chosen, for example by dragging onto it. */
    readonly initial?: string | undefined;
    readonly onClose: () => void;
}

export function IncludeDialog({subject, initial = "", onClose}: DialogProps): ReactElement {
    const workspace = useWorkspace();
    const [group, setGroupId] = useState(initial);
    const [limited, setLimitChosen] = useState(false);
    const [chosen, setEnvironmentIds] = useState<ReadonlySet<string>>(new Set());
    const node: ScopeNode | undefined = subject.kind === "scope" ? subject.node : undefined;
    const receivers: readonly ScopeNode[] = listReceivers(workspace, node);
    const receiver: ScopeNode | undefined = receivers.find(({scope}) => scope.id === group);
    const name: string = nameSubject(subject);

    function describeChange(): GroupChange | undefined {
        if (group === "" || (limited && chosen.size === 0)) {
            return undefined;
        }

        if (subject.kind === "instances") {
            return {includeInstanceIds: subject.items.map(item => item.id)};
        }

        return {
            includeScopes: [{
                scopeId: subject.node.scope.id,
                ...(limited ? {environmentIds: [...chosen]} : {}),
            }],
        };
    }

    function toggle(environmentId: string, included: boolean): void {
        const next = new Set(chosen);

        if (included) {
            next.add(environmentId);
        } else {
            next.delete(environmentId);
        }

        setEnvironmentIds(next);
    }

    return (
        <ChangeDialog
            title={`Add ${name} to a group`}
            action="Add to group"
            outcome={`${name} added to ${receiver?.scope.name ?? "the group"}`}
            groupId={group}
            change={describeChange()}
            onClose={onClose}
        >
            <Callout>
                <span className="font-semibold text-ink">Settings stay as they are.</span> {explainSettings(subject)}
            </Callout>
            <Field label="Group">
                {links => (
                    <Select {...links} autoFocus value={group} onChange={event => setGroupId(event.target.value)}>
                        <option value="" disabled>Choose a group</option>
                        {receivers.map(item => (
                            <option key={item.scope.id} value={item.scope.id}>
                                {describePath(item, workspace.name)}
                            </option>
                        ))}
                    </Select>
                )}
            </Field>
            {node?.scope.kind === "application" && workspace.environments.length > 1 && (
                <div>
                    <Checkbox
                        label="Only some environments"
                        note="Otherwise its instances in every environment belong to the group, including later ones."
                        checked={limited}
                        onChange={setLimitChosen}
                    />
                    {limited && (
                        <fieldset className="mt-1 ml-6.5">
                            <legend className="sr-only">Environments</legend>
                            {workspace.environments.map(item => (
                                <Checkbox
                                    key={item.id}
                                    label={item.name}
                                    checked={chosen.has(item.id)}
                                    onChange={included => toggle(item.id, included)}
                                />
                            ))}
                        </fieldset>
                    )}
                </div>
            )}
        </ChangeDialog>
    );
}

export interface IncludedMember {
    readonly kind: Schema<"GroupMember">["kind"];
    readonly id: string;
    readonly name: string;
}

interface RemovalProps {
    readonly group: ScopeNode;
    readonly member: IncludedMember;
    readonly onClose: () => void;
}

/** Takes something out of a group that includes it. Its home and its settings are not affected. */
export function ExcludeDialog({group, member, onClose}: RemovalProps): ReactElement {
    const {kind, id, name} = member;
    const place: string = group.scope.name;

    return (
        <ChangeDialog
            title={`Remove ${name} from ${place}?`}
            action="Remove from group"
            tone="danger"
            outcome={`${name} removed from ${place}`}
            groupId={group.scope.id}
            change={kind === "instance" ? {removeInstanceIds: [id]} : {removeScopeIds: [id]}}
            onClose={onClose}
        >
            <p>
                {name} stays where it lives, keeps its settings, and goes on running. Only its place in {place} ends,
                with the access that came through it.
            </p>
        </ChangeDialog>
    );
}
