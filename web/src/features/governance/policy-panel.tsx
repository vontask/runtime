import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {policiesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

import {AddPolicy} from "./add-policy";
import {PolicyTable} from "./policy-table";

export function PolicyPanel(): ReactElement {
    const {id, holds} = useWorkspace();
    const {data, error, refetch} = useQuery(policiesQuery(id));

    const create: ReactElement | false = holds("policy.manage") && <AddPolicy primary />;

    return (
        <>
            {error !== null && <Failure error={error} subject="policies" retry={refetch} />}
            {data === undefined && error === null && <Pending rows={3} />}
            {data?.length === 0 && (
                <Empty title="Nothing needs approval" action={create}>
                    Anyone with permission publishes and deploys directly, and the activity log records it.
                </Empty>
            )}
            {data !== undefined && data.length > 0 && (
                <Section
                    title="In force"
                    note="The closest policy of a kind decides, together with every mandatory one above it."
                    actions={create}
                >
                    <PolicyTable policies={data} />
                </Section>
            )}
        </>
    );
}
