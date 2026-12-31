import {useParams} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {useWorkspace, type Workspace} from "@/app/workspace";
import {Page} from "@/ui/page";
import {ViewTabs} from "@/ui/view-tabs";

import {DeliverySection} from "./delivery-section";
import {InstallationPanel} from "./installation-panel";
import {IntegrityPanel} from "./integrity-panel";
import {RecordList} from "./record-list";

interface ActivityView {
    readonly key: string;
    readonly label: string;
    readonly allowed: (workspace: Workspace) => boolean;
}

const VIEWS: readonly ActivityView[] = [
    {key: "records", label: "Records", allowed: () => true},
    // These cover every record, so access to a part of the workspace is not enough.
    {key: "integrity", label: "Integrity", allowed: ({can}) => can("audit.read")},
    {key: "delivery", label: "Delivery", allowed: ({can}) => can("audit.read")},
    {key: "installation", label: "Installation", allowed: ({principal}) => principal.user?.administrator ?? false},
];

export function ActivityPage(): ReactElement {
    const workspace: Workspace = useWorkspace();
    const {id, slug} = workspace;
    const {view: segment} = useParams({strict: false});
    const views: readonly ActivityView[] = VIEWS.filter(view => view.allowed(workspace));
    const current: string = views.find(view => view.key === segment)?.key ?? "records";

    return (
        <Page
            title="Activity"
            summary="What people, tokens, and agents changed or revealed, and which actions were refused."
            tabs={views.length > 1 && (
                <ViewTabs
                    label="Activity pages"
                    tabs={views.map(({key, label}) => ({
                        key,
                        label,
                        selected: key === current,
                        link: key === "records"
                            ? {to: "/$workspace/activity", params: {workspace: slug}}
                            : {to: "/$workspace/activity/$view", params: {workspace: slug, view: key}},
                    }))}
                />
            )}
        >
            {current === "records" && <RecordList chain={id} />}
            {current === "integrity" && <IntegrityPanel chain={id} />}
            {current === "delivery" && <DeliverySection chain={id} />}
            {current === "installation" && <InstallationPanel />}
        </Page>
    );
}
