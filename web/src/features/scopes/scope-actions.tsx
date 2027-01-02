import type {ReactElement} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {ScopeHoldDialog} from "@/features/fleet/holds";
import {HomeDialog} from "@/features/groups/home-dialog";
import {ExcludeDialog, IncludeDialog, type IncludedMember} from "@/features/groups/include-dialog";
import {PlaceDialog} from "@/features/groups/place-dialog";
import {RuleDialog} from "@/features/groups/rule-dialog";
import {Item} from "@/ui/menu";

import {ArchiveDialog} from "./archive-dialogs";
import {ScopeDialog, type ScopeIntent} from "./scope-dialog";

/** Something that somebody has started doing with a scope, which a dialog then completes. */
export type ScopeAction =
    | ScopeIntent
    | {readonly kind: "include" | "home"; readonly node: ScopeNode; readonly target?: string}
    | {readonly kind: "rule" | "archive" | "hold"; readonly node: ScopeNode}
    /** Something was dropped on a group, which can mean two things. */
    | {readonly kind: "drop"; readonly node: ScopeNode; readonly target: ScopeNode}
    | {readonly kind: "exclude"; readonly node: ScopeNode; readonly member: IncludedMember};

export interface Placement {
    readonly include: boolean;
    readonly move: boolean;
}

/** What dropping a scope on another could mean, given what the reader may do. Undefined means nothing. */
export function resolvePlacement(
    {can}: Pick<Workspace, "can">,
    node: ScopeNode,
    target: ScopeNode,
): Placement | undefined {
    const {id, kind} = target.scope;

    if (kind === "application" || target === node.parent || traceLineage(target).includes(node)) {
        return undefined;
    }

    const include: boolean = kind === "group" && can("group.manage", {scopeId: id});
    const move: boolean = can("scope.manage", {scopeId: id}) && can("scope.manage", {scopeId: node.scope.id});

    return include || move ? {include, move} : undefined;
}

interface ItemsProps {
    readonly node: ScopeNode;
    /** The group that includes the node where its menu was opened. */
    readonly holder?: ScopeNode | undefined;
    readonly onIntend: (action: ScopeAction) => void;
}

/** The menu of a scope. Adding to a group and moving are always two entries. */
export function ScopeItems({node, holder, onIntend}: ItemsProps): ReactElement {
    const {can, holds} = useWorkspace();
    const {id, kind, name} = node.scope;
    const manageable: boolean = can("scope.manage", {scopeId: id});
    const vacant: boolean = kind === "group" && node.children.length === 0;

    return (
        <>
            {manageable && kind !== "application" && (
                <>
                    <Item icon="application" onSelect={() => onIntend({kind: "application", node})}>
                        New application
                    </Item>
                    <Item icon="group" onSelect={() => onIntend({kind: "group", node})}>New group</Item>
                </>
            )}
            {kind === "group" && can("group.manage", {scopeId: id}) && (
                <Item icon="link" onSelect={() => onIntend({kind: "rule", node})}>Include by rule</Item>
            )}
            {kind !== "root" && holds("group.manage") && (
                <Item
                    icon="link"
                    note="Settings stay as they are"
                    onSelect={() => onIntend({kind: "include", node})}
                >
                    Add to group
                </Item>
            )}
            {kind !== "root" && manageable && (
                <>
                    <Item
                        icon="group"
                        note="Settings change with it"
                        onSelect={() => onIntend({kind: "home", node})}
                    >
                        Move
                    </Item>
                    <Item icon="draft" onSelect={() => onIntend({kind: "edit", node})}>Rename</Item>
                </>
            )}
            {can("instance.control", {scopeId: id}) && (
                <Item icon="hold" note="Keeps every instance stopped" onSelect={() => onIntend({kind: "hold", node})}>
                    Hold
                </Item>
            )}
            {holder !== undefined && kind !== "root" && can("group.manage", {scopeId: holder.scope.id}) && (
                <Item
                    icon="close"
                    onSelect={() => onIntend({kind: "exclude", node: holder, member: {kind, id, name}})}
                >
                    Remove from {holder.scope.name}
                </Item>
            )}
            {kind !== "root" && (manageable || (vacant && can("group.manage", {scopeId: id}))) && (
                <Item icon="archive" danger onSelect={() => onIntend({kind: "archive", node})}>Archive</Item>
            )}
        </>
    );
}

interface DialogsProps {
    readonly action: ScopeAction;
    readonly onIntend: (action: ScopeAction) => void;
    readonly onClose: () => void;
}

export function ScopeDialogs({action, onIntend, onClose}: DialogsProps): ReactElement {
    const workspace = useWorkspace();
    const {node} = action;

    switch (action.kind) {
        case "application":
        case "group":
        case "edit":
            return <ScopeDialog intent={{kind: action.kind, node}} onClose={onClose} />;
        case "include":
            return <IncludeDialog subject={{kind: "scope", node}} initial={action.target} onClose={onClose} />;
        case "home":
            return <HomeDialog node={node} initial={action.target} onClose={onClose} />;
        case "rule":
            return <RuleDialog node={node} onClose={onClose} />;
        case "hold":
            return (
                <ScopeHoldDialog
                    scopeId={node.scope.id}
                    name={node.scope.kind === "root" ? workspace.name : node.scope.name}
                    onClose={onClose}
                />
            );
        case "archive":
            return <ArchiveDialog scope={node.scope} onClose={onClose} />;
        case "exclude":
            return <ExcludeDialog group={node} member={action.member} onClose={onClose} />;
        case "drop": {
            const {id: target, kind, name} = action.target.scope;
            const placement: Placement | undefined = resolvePlacement(workspace, node, action.target);

            return (
                <PlaceDialog
                    name={node.scope.name}
                    target={kind === "root" ? workspace.name : name}
                    onInclude={placement?.include === true
                        ? () => onIntend({kind: "include", node, target})
                        : undefined}
                    onMove={placement?.move === true ? () => onIntend({kind: "home", node, target}) : undefined}
                    onClose={onClose}
                />
            );
        }
    }
}
