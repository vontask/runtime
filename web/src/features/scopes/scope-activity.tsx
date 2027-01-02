import type {ReactElement} from "react";

import {reachesIncluded, type ScopeNode} from "@/api/access";
import {useWorkspace} from "@/app/workspace";
import {RecordList} from "@/features/history/record-list";
import {Empty} from "@/ui/notice";

/** What happened to a group and everything in it, or to an application. */
export function ScopeActivity({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, can} = useWorkspace();
    const {id: scopeId, kind, name} = node.scope;

    if (!can("audit.read", {scopeId})) {
        return (
            <Empty title="You cannot read this activity">
                The audit log shows who did what, so reading it needs its own permission. A workspace administrator can
                grant it for {name}.
            </Empty>
        );
    }

    return (
        <>
            {kind === "group" && (
                <p className="mb-4 max-w-prose text-ink-soft">
                    {reachesIncluded(node)
                        ? "What concerns this group, what belongs to it, and what it includes now. Records of an "
                            + "included member appear only if you may read the activity where it lives."
                        : "What concerns this group and everything in it."}
                </p>
            )}
            <RecordList chain={id} place={kind === "group" ? {groupId: scopeId} : {scopeId}} />
        </>
    );
}
