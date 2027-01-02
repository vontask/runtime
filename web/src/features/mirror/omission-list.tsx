import {useInfiniteQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import {mirrorOmissionsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

export function OmissionList(): ReactElement {
    const {id, findScope, findEnvironment} = useWorkspace();
    const query = useInfiniteQuery(mirrorOmissionsQuery(id));
    const items = query.data?.pages.flatMap(page => page.items);

    return (
        <div id="withheld" className="mt-9">
            <Section
                title="Excluded from the repository"
                note="The newest commit names these entries without their content, because a credential was detected in
                    it. A recovery cannot restore them, so keep another copy or turn the values into secrets."
            >
                {query.error !== null && items === undefined && (
                    <Failure error={query.error} subject="the omitted entries" retry={query.refetch} />
                )}
                {items === undefined && query.error === null && <Pending />}
                {items !== undefined && (
                    <>
                        <Ledger label="Omitted entries" columns={["Entry", "Kind", "Held at", "Reason"]}>
                            {items.map(item => (
                                <tr key={`${item.entryId ?? item.templateId}/${item.version ?? ""}`}>
                                    <Cell>
                                        <span className="font-mono text-code break-all">{item.path}</span>
                                        {item.version !== undefined && ` version ${item.version}`}
                                    </Cell>
                                    <Cell label="Kind">{item.kind}</Cell>
                                    <Cell label="Held at">
                                        {findScope(item.scopeId)?.scope.name ?? "A scope you cannot see"}
                                        {item.environmentId !== undefined
                                            && `, ${findEnvironment(item.environmentId)?.name ?? "one environment"}`}
                                    </Cell>
                                    <Cell label="Reason">
                                        {item.reason === "credential"
                                            ? "Credential detected"
                                            : "Allowed in Runtime, but not for the mirror"}
                                    </Cell>
                                </tr>
                            ))}
                        </Ledger>
                        <More query={query} label="Load more" />
                    </>
                )}
            </Section>
        </div>
    );
}
