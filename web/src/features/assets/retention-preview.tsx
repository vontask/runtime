import {useQuery} from "@tanstack/react-query";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {retentionPreviewQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {formatBytes} from "@/features/configuration/layers";
import {Failure, Pending} from "@/ui/notice";

import {countDays} from "./retention-text";

interface PreviewProps {
    readonly rule: Schema<"ContentRetention">;
}

function count(quantity: number, noun: string): string {
    return `${quantity.toLocaleString("en-AU")} ${noun}${quantity === 1 ? "" : "s"}`;
}

/** What a rule would remove if it applied now. */
export function RetentionPreview({rule}: PreviewProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(retentionPreviewQuery(id, rule));

    if (error !== null) {
        return <Failure error={error} subject="what this would remove" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending rows={1} />;
    }

    const {releases, versions, dueVersions, size} = data;

    if (releases === 0 && versions === 0) {
        return <p>Nothing would be removed at the moment.</p>;
    }

    return (
        <p>
            {releases > 0 && `${count(releases, "release")} could no longer be deployed. `}
            {versions > 0 && `${count(versions, "asset version")} would lose their content after ${
                countDays(rule.graceDays)} without use, which frees ${formatBytes(size)}. `}
            {dueVersions > 0 && `${count(dueVersions, "version")} would go within the hour.`}
        </p>
    );
}
