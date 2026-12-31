import {useMutation, useQueryClient} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {api, settle, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {resolveKind} from "@/features/configuration/layers";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Cell, Ledger} from "@/ui/ledger";
import {useToast} from "@/ui/toast";

import {describeKind, KIND_ICONS} from "./change-text";

type Change = Schema<"Change">;

interface ChangeProps {
    readonly draftId: string;
    readonly changes: readonly Change[];
    readonly conflicts: ReadonlySet<string>;
    readonly editable: boolean;
}

export function ChangeTable({draftId, changes, conflicts, editable}: ChangeProps): ReactElement {
    const {id, slug, findScope, findEnvironment, can} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const removal = useMutation({
        mutationFn: (changeId: string) => settle(api.DELETE(
            "/workspaces/{workspaceId}/drafts/{draftId}/changes/{changeId}",
            {params: {path: {workspaceId: id, draftId, changeId}}},
        )),
        onError: error => announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });

    return (
        <Ledger label="Changes" columns={["What", "Kind", "On", "Applies to", ""]}>
            {changes.map(change => {
                const {scopeId, environmentId, kind, path} = change;

                return (
                    <tr key={change.id}>
                        <Cell>
                            <span className="inline-flex items-baseline gap-2">
                                <Icon name={KIND_ICONS[kind]} className="self-center text-ink-mute" />
                                <Link
                                    to="/$workspace/scopes/$scopeId/$view"
                                    params={{workspace: slug, scopeId, view: "configuration"}}
                                    search={previous => ({
                                        env: findEnvironment(environmentId)?.slug ?? previous.env,
                                        item: `${resolveKind(kind)}:${path}`,
                                    })}
                                    className={`font-mono text-code font-semibold break-all decoration-edge underline-offset-3 hover:underline ${change.delete ? "line-through" : ""}`}
                                >
                                    {kind === "workload" ? "How it runs" : path}
                                </Link>
                            </span>
                            {conflicts.has(change.id) && <span className="ml-2 text-note text-warn">Conflict</span>}
                        </Cell>
                        <Cell label="Kind">
                            {describeKind(change)}
                            {change.mandatory && <span className="ml-2 text-note text-ink-mute">Mandatory</span>}
                        </Cell>
                        <Cell label="On"><ScopeLink scopeId={scopeId} /></Cell>
                        <Cell label="Applies to">{findEnvironment(environmentId)?.name ?? "All environments"}</Cell>
                        <Cell>
                            {editable && findScope(scopeId) !== undefined
                                && can("config.write", {scopeId, environmentId}) && (
                                <Button
                                    small
                                    tone="quiet"
                                    disabled={removal.isPending}
                                    onClick={() => removal.mutate(change.id)}
                                >
                                    Remove
                                </Button>
                            )}
                        </Cell>
                    </tr>
                );
            })}
        </Ledger>
    );
}
