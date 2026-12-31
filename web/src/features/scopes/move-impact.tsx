import {useInfiniteQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {movePreviewQuery, type MoveRequest} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ImpactList} from "@/features/drafts/impact-list";
import {Violations} from "@/features/drafts/violations";
import {More} from "@/ui/ledger";
import {Failure, Pending} from "@/ui/notice";

/** Shows what each application would receive after a move, and what would prevent it. */
export function MoveImpact({scopeId, parentId}: MoveRequest): ReactElement {
    const {id} = useWorkspace();
    const preview = useInfiniteQuery(movePreviewQuery(id, {scopeId, parentId}));

    if (preview.error !== null) {
        return <Failure error={preview.error} subject="the impact" retry={preview.refetch} />;
    }

    if (!preview.isSuccess) {
        return <Pending rows={3} label="Working out the impact" />;
    }

    const {pages} = preview.data;

    const introduced: readonly Schema<"Violation">[] = (pages[0]?.violations ?? [])
        .filter(violation => violation.introduced);

    return (
        <div>
            {introduced.length > 0 && <Violations title="This move is not possible yet" violations={introduced} />}
            <ImpactList source={{kind: "move", scopeId, parentId}} items={pages.flatMap(page => page.items)} />
            <More query={preview} />
        </div>
    );
}
