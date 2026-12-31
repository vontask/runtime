import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {ViewTabs} from "@/ui/view-tabs";

interface TabsProps {
    readonly current: "instances" | "bulk" | "retained";
}

export function InstanceTabs({current}: TabsProps): ReactElement {
    const {slug} = useWorkspace();
    const params = {workspace: slug};

    return (
        <ViewTabs
            label="Instance lists"
            tabs={[
                {
                    key: "instances",
                    label: "Current",
                    selected: current === "instances",
                    link: {to: "/$workspace/instances", params},
                },
                {
                    key: "bulk",
                    label: "Bulk operations",
                    selected: current === "bulk",
                    link: {to: "/$workspace/bulk-operations", params},
                },
                {
                    key: "retained",
                    label: "Data kept after removal",
                    selected: current === "retained",
                    link: {to: "/$workspace/retained-data", params},
                },
            ]}
        />
    );
}
