import {useQuery} from "@tanstack/react-query";
import {useNavigate, useSearch} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {backupSummaryQuery, instancesQuery, restoresQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Choice} from "@/ui/field";
import {Failure, Refusal} from "@/ui/notice";
import {Page} from "@/ui/page";

import {BackupList} from "./backup-list";
import {CreateDialog, ImportDialog} from "./backup-dialogs";
import {BatchList} from "./batch-list";
import {PolicyDialog} from "./policy-dialogs";
import {PolicyList} from "./policy-list";
import {RestoreSection} from "./restore-section";

type View = "backups" | "restores" | "policies" | "batches";

function describeSummary({covered, instances, inProgress, failed}: Schema<"BackupSummary">): string {
    const coverage: string = `${covered} of ${instances} instances have a backup`;
    const running: string = inProgress > 0 ? `, ${inProgress} in progress` : "";

    if (failed === 0) {
        return `${coverage}${running}.`;
    }

    return `${coverage}${running}, and ${failed} ${failed === 1 ? "backup" : "backups"} failed.`;
}

export function BackupsPage(): ReactElement {
    const {id, slug, can, tree} = useWorkspace();
    const [view, setView] = useState<View>("backups");
    const [dialog, setDialog] = useState<"create" | "import" | "policy">();
    const [actionError, setActionError] = useState<unknown>(undefined);
    /** The one instance whose backups are listed, which links from its page set. */
    const instanceId: string | undefined = useSearch({strict: false, select: search => search.item});
    const navigate = useNavigate();
    const summary = useQuery(backupSummaryQuery(id));
    const instances = useQuery(instancesQuery(id));
    const restores = useQuery(restoresQuery(id));
    const creatable: boolean = can("backup.create") || can("backup.create", {scopeId: ""});
    const manageable: boolean = can("schedule.manage", {scopeId: tree.root?.scope.id ?? ""});
    const names = new Map((instances.data ?? []).map(item => [item.id, item.name]));
    const unaccepted: number = (restores.data ?? []).filter(restore => restore.state === "restored").length;
    const close = (): void => setDialog(undefined);

    const views = [
        {value: "backups", label: "Backups"},
        {value: "restores", label: unaccepted > 0 ? `Restores (${unaccepted})` : "Restores"},
        {value: "policies", label: "Policies"},
        {value: "batches", label: "Batches"},
    ] as const;

    return (
        <Page
            fill={view === "backups"}
            title="Backups"
            summary={summary.data !== undefined && instanceId === undefined && describeSummary(summary.data)}
            actions={(
                <>
                    {view === "backups" && creatable && (
                        <>
                            <Button onClick={() => setDialog("import")}>Import panel backup</Button>
                            <Button tone="primary" icon="add" onClick={() => setDialog("create")}>
                                Back up instance
                            </Button>
                        </>
                    )}
                    {view === "policies" && manageable && (
                        <Button tone="primary" icon="add" onClick={() => setDialog("policy")}>New policy</Button>
                    )}
                </>
            )}
        >
            {summary.error !== null && (
                <Failure error={summary.error} subject="the backup summary" retry={summary.refetch} />
            )}
            <div className="mb-4">
                <Choice label="Show" value={view} options={views} onChange={setView} />
            </div>
            <Refusal error={actionError} />
            {view === "backups" && (
                <BackupList
                    names={names}
                    instanceId={instanceId}
                    onWiden={() => void navigate({
                        to: "/$workspace/backups",
                        params: {workspace: slug},
                        search: previous => ({env: previous.env}),
                    })}
                />
            )}
            {view === "restores" && <RestoreSection names={names} onError={setActionError} />}
            {view === "policies" && <PolicyList instances={instances.data ?? []} />}
            {view === "batches" && <BatchList />}
            {dialog === "create" && <CreateDialog instances={instances.data ?? []} onClose={close} />}
            {dialog === "import" && <ImportDialog instances={instances.data ?? []} onClose={close} />}
            {dialog === "policy" && <PolicyDialog onClose={close} />}
        </Page>
    );
}
