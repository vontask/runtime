import type {ReactElement} from "react";

import type {AccessFilter} from "@/api/queries";
import {Button} from "@/ui/button";
import {useToast} from "@/ui/toast";

interface ExportProps {
    readonly workspace: string;
    readonly filter: AccessFilter;
}

/** Downloads the access that matches the current filters, across every page of results. */
export function ExportButton({workspace, filter}: ExportProps): ReactElement {
    const announce = useToast();

    async function download(): Promise<void> {
        const query = new URLSearchParams();

        query.set("format", "csv");

        for (const key of Object.keys(filter) as (keyof AccessFilter)[]) {
            const value: string | undefined = filter[key];

            if (value !== undefined && value !== "") {
                query.set(key, value);
            }
        }

        try {
            const response = await fetch(`/api/v1/workspaces/${workspace}/access/export?${query.toString()}`);

            if (!response.ok) {
                announce("The access export failed.", true);

                return;
            }

            const blob = await response.blob();
            const address = URL.createObjectURL(blob);
            const link = document.createElement("a");

            link.href = address;
            link.download = "access.csv";
            link.click();
            URL.revokeObjectURL(address);
        } catch {
            announce("The access export failed.", true);
        }
    }

    return <Button icon="download" onClick={() => void download()}>Export CSV</Button>;
}
