import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {backupBatchesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";

export function BatchList(): ReactElement {
    const {id} = useWorkspace();
    const batches = useQuery(backupBatchesQuery(id));

    return (
        <>
            {batches.error !== null && (
                <Failure error={batches.error} subject="backup batches" retry={batches.refetch} />
            )}
            {batches.isPending && <Pending rows={2} />}
            {batches.data?.length === 0 && (
                <Empty title="No batches">The CLI and API can back up or restore many instances at once.</Empty>
            )}
            {batches.data !== undefined && batches.data.length > 0 && (
                <Ledger label="Backup batches" columns={["Action", "State", "Instances", "Created"]}>
                    {batches.data.map(batch => (
                        <tr key={batch.id}>
                            <Cell>{batch.action}</Cell>
                            <Cell label="State">{batch.state}</Cell>
                            <Cell label="Instances">{batch.items.length}</Cell>
                            <Cell label="Created"><Moment at={batch.createdAt} /></Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
        </>
    );
}
