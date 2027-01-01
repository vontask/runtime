import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Scope} from "@/api/access";
import {formerScopesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {DeleteDialog, RestoreDialog} from "@/features/scopes/archive-dialogs";
import {findBlocker, findUsed, listArchives, useFormer} from "@/features/scopes/former";
import {Button} from "@/ui/button";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

interface Intent {
    readonly kind: "restore" | "delete";
    readonly scope: Scope;
}

/** Applications and groups that are out of use, each of which can be restored or deleted for good. */
export function ArchivePanel(): ReactElement {
    const {id, can, findScope} = useWorkspace();
    const [intent, setDialogIntent] = useState<Intent>();
    const query = useQuery(formerScopesQuery(id));
    const former = useFormer();
    const archives: readonly Scope[] = listArchives(former);

    function manages({kind, id: scopeId}: Scope): boolean {
        const place = {scopeId: findUsed(former, known => findScope(known) !== undefined, scopeId)};

        // Whoever manages groups may also do this to one in which nothing lives.
        const vacant: boolean = kind === "group"
            && ![...former.values()].some(item => item.parentId === scopeId && item.deletedAt === undefined);

        return place.scopeId !== undefined && (can("scope.manage", place) || (vacant && can("group.manage", place)));
    }

    function close(): void {
        setDialogIntent(undefined);
    }

    if (query.error !== null) {
        return <Failure error={query.error} subject="the archive" retry={query.refetch} />;
    }

    if (query.isPending) {
        return <Pending rows={3} />;
    }

    if (archives.length === 0) {
        return (
            <Empty title="Nothing is archived">
                Archive an application or group that you no longer run from its menu. It leaves every list, and its
                settings and history wait here until you restore or delete it.
            </Empty>
        );
    }

    return (
        <>
            <Section title="Applications and groups" note="Restoring a group restores what was archived with it.">
                <Ledger label="Archived applications and groups" columns={["Name", "Path", "Archived", ""]}>
                    {archives.map(scope => {
                        const blocker: Scope | undefined = findBlocker(former, scope);

                        return (
                            <tr key={scope.id}>
                                <Cell>
                                    <span className="font-medium">{scope.name}</span>
                                    {blocker !== undefined && (
                                        <span className="block text-note text-ink-mute">
                                            Restore {blocker.name} first
                                        </span>
                                    )}
                                </Cell>
                                <Cell label="Path"><code className="font-mono text-code">{scope.path}</code></Cell>
                                <Cell label="Archived">
                                    {scope.archivedAt !== undefined && <Moment at={scope.archivedAt} />}
                                </Cell>
                                <Cell>
                                    {manages(scope) && (
                                        <span className="flex justify-end gap-1">
                                            <Button
                                                small
                                                tone="quiet"
                                                aria-label={`Restore ${scope.name}`}
                                                disabled={blocker !== undefined}
                                                onClick={() => setDialogIntent({kind: "restore", scope})}
                                            >
                                                Restore
                                            </Button>
                                            <Button
                                                small
                                                tone="quiet"
                                                aria-label={`Delete ${scope.name}`}
                                                onClick={() => setDialogIntent({kind: "delete", scope})}
                                            >
                                                Delete
                                            </Button>
                                        </span>
                                    )}
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            </Section>
            {intent?.kind === "restore" && <RestoreDialog scope={intent.scope} onClose={close} />}
            {intent?.kind === "delete" && <DeleteDialog scope={intent.scope} onClose={close} />}
        </>
    );
}
