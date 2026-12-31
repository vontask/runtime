import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {traceLineage, type ScopeNode} from "@/api/access";
import {api, unwrap} from "@/api/client";
import {moveAccessQuery} from "@/api/queries";
import {useWorkspace, type Workspace} from "@/app/workspace";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {MoveImpact} from "@/features/scopes/move-impact";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {GroupPreview} from "./group-preview";

/** Places where something could live instead of in its present home. */
export function listHomes({tree, can}: Pick<Workspace, "tree" | "can">, node: ScopeNode): readonly ScopeNode[] {
    return [...tree.nodes.values()].filter(candidate => candidate.scope.kind !== "application"
        && candidate !== node.parent
        && can("scope.manage", {scopeId: candidate.scope.id})
        && !traceLineage(candidate).includes(node));
}

function nameHome(node: ScopeNode | undefined, workspace: string): string {
    return node === undefined || node.scope.kind === "root" ? workspace : node.scope.name;
}

interface DialogProps {
    readonly node: ScopeNode;
    readonly initial?: string | undefined;
    readonly onClose: () => void;
}

/** Moves a scope. Unlike adding it to a group, this changes the settings and the access that it inherits. */
export function HomeDialog({node, initial = "", onClose}: DialogProps): ReactElement {
    const workspace = useWorkspace();
    const {id, name: root} = workspace;
    const {scope, parent} = node;
    const [home, setHomeId] = useState(initial);
    const client = useQueryClient();
    const announce = useToast();
    const homes: readonly ScopeNode[] = listHomes(workspace, node);
    const chosen: ScopeNode | undefined = homes.find(candidate => candidate.scope.id === home);
    const preview = useQuery({...moveAccessQuery(id, scope.id, home), enabled: home !== ""});

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PATCH("/workspaces/{workspaceId}/scopes/{scopeId}", {
            params: {path: {workspaceId: id, scopeId: scope.id}},
            body: {parentId: home},
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id]});

            announce(`${scope.name} now lives in ${nameHome(chosen, root)}`);

            onClose();
        },
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "scope.move", resourceId: scope.id, parentId: home}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open wide title={`Change the home of ${scope.name}`} onClose={onClose}>
            <Form
                action="Change home"
                busy={mutation.isPending}
                blocked={home === "" || preview.data === undefined}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="New home" hint={`Lives in ${nameHome(parent, root)} now.`}>
                    {links => (
                        <Select {...links} autoFocus value={home} onChange={event => setHomeId(event.target.value)}>
                            <option value="" disabled>Choose where it should live</option>
                            {homes.map(item => (
                                <option key={item.scope.id} value={item.scope.id}>
                                    {item.scope.kind === "root" ? `${root} (workspace)` : describePath(item, root)}
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                {chosen !== undefined && (
                    <>
                        <Callout tone="warning">
                            <span className="font-semibold">Settings change.</span> {scope.name}
                            {scope.kind === "group" ? " and everything that lives in it" : ""} will use the settings
                            of {nameHome(chosen, root)} instead of those of {nameHome(parent, root)}. This publishes a
                            revision. Running instances keep their release until the next deployment.
                        </Callout>
                        <section>
                            <h3 className="mb-1.5 font-semibold">Affected applications</h3>
                            <MoveImpact scopeId={scope.id} parentId={home} />
                        </section>
                        <GroupPreview query={preview} />
                    </>
                )}
            </Form>
        </Dialog>
    );
}
