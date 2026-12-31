import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {policiesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

import {PolicyDialog} from "./policy-dialog";
import {PolicyTable} from "./policy-table";

export function PolicyPanel(): ReactElement {
    const {id, holds} = useWorkspace();
    const {data, error, refetch} = useQuery(policiesQuery(id));
    const [adding, setCreatorOpen] = useState(false);

    const create: ReactElement | false = holds("policy.manage") && (
        <Button tone="primary" icon="add" onClick={() => setCreatorOpen(true)}>Add policy</Button>
    );

    return (
        <>
            {error !== null && <Failure error={error} subject="policies" retry={refetch} />}
            {data === undefined && error === null && <Pending rows={3} />}
            {data?.length === 0 && (
                <Empty title="Nothing needs approval" action={create}>
                    Anyone with permission publishes and deploys directly, and the activity log records it. That stays
                    so until somebody adds a policy.
                </Empty>
            )}
            {data !== undefined && data.length > 0 && (
                <Section
                    title="Policies"
                    note="The closest policy decides, with every mandatory one above it. Nothing else needs approval."
                    actions={create}
                >
                    <PolicyTable policies={data} />
                </Section>
            )}
            {adding && <PolicyDialog policy={undefined} onClose={() => setCreatorOpen(false)} />}
        </>
    );
}
