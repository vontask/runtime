import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type ApiError, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Choice, Field, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";

import {useDraft} from "./working-draft";

type Mode = Schema<"RevertMode">;

interface Omission {
    readonly skipped: readonly Schema<"RevertSkip">[];
    readonly incomplete: boolean;
}

const NOTES: Readonly<Record<Mode, string>> = {
    undo: "Takes back what this revision wrote. Anything that was changed again since then stays as it is.",
    restore: "Returns everything to its state at this revision, which also takes back what later revisions changed.",
};

/** Reads what a refused revert left out, which the server sends with the refusal. */
export function readOmission(error: unknown): Omission | undefined {
    if (!isCode(error, "nothing_to_revert")) {
        return undefined;
    }

    const {skipped, incomplete} = (error as ApiError).details;

    return {skipped: Array.isArray(skipped) ? skipped as Omission["skipped"] : [], incomplete: incomplete === true};
}

interface DialogProps {
    readonly number: number;
    /** A revision that moved a scope can be returned to, but wrote nothing that could be undone. */
    readonly moved: boolean;
    readonly onClose: () => void;
}

/** Drafts a revert. Publishing it is a separate step, with the same preview and approval as any other draft. */
export function RevertDialog({number, moved, onClose}: DialogProps): ReactElement {
    const {id, slug, name, tree, environments} = useWorkspace();
    const [mode, setMode] = useState<Mode>(moved ? "restore" : "undo");
    const [scopeId, setScopeId] = useState("");
    const [environmentId, setEnvironmentId] = useState("");
    const {select} = useDraft();
    const client = useQueryClient();
    const navigate = useNavigate();

    async function open(draftId: string): Promise<void> {
        await navigate({
            to: "/$workspace/drafts/$draftId",
            params: {workspace: slug, draftId},
            search: previous => ({env: previous.env}),
        });
    }

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/revisions/{number}/revert", {
            params: {path: {workspaceId: id, number}},
            body: {
                mode,
                ...(scopeId === "" ? {} : {scopeId}),
                ...(environmentId === "" ? {} : {environmentId}),
            },
        })),
        onSuccess: async ({draft, skipped, incomplete}) => {
            select(draft.id);

            await client.invalidateQueries({queryKey: [id, "draft"]});

            if (skipped.length === 0 && !incomplete) {
                await open(draft.id);
            }
        },
    });

    const {data: result} = mutation;

    if (result !== undefined) {
        return (
            <Dialog open wide title="The revert leaves something out" onClose={onClose}>
                <Form
                    action="Open the draft"
                    busy={false}
                    error={null}
                    onSubmit={() => void open(result.draft.id)}
                    onCancel={onClose}
                    dismissal="Close"
                >
                    <OmissionList {...result} />
                </Form>
            </Dialog>
        );
    }

    const omission: Omission | undefined = readOmission(mutation.error);

    return (
        <Dialog
            open
            title={`Revert revision ${number}?`}
            summary="This creates a draft that you can review. Nothing changes until you publish it."
            onClose={onClose}
        >
            <Form
                action="Create draft"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {!moved && (
                    <Choice
                        label="What to revert"
                        value={mode}
                        options={[
                            {value: "undo", label: "Undo this revision"},
                            {value: "restore", label: "Return to this revision"},
                        ]}
                        onChange={setMode}
                    />
                )}
                <p className="text-ink-soft">{NOTES[mode]} It never moves an application or group back to its old place.</p>
                <Field label="Where">
                    {links => (
                        <Select {...links} value={scopeId} onChange={event => setScopeId(event.target.value)}>
                            <option value="">Everywhere you can edit</option>
                            {[...tree.nodes.values()].filter(node => node.scope.kind !== "root").map(node => (
                                <option key={node.scope.id} value={node.scope.id}>{describePath(node, name)}</option>
                            ))}
                        </Select>
                    )}
                </Field>
                <Field label="Environment" hint="Choosing one covers only what is set for that environment alone.">
                    {links => (
                        <Select
                            {...links}
                            value={environmentId}
                            onChange={event => setEnvironmentId(event.target.value)}
                        >
                            <option value="">All environments</option>
                            {environments.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
                        </Select>
                    )}
                </Field>
                {omission !== undefined && <OmissionList {...omission} />}
            </Form>
        </Dialog>
    );
}

function OmissionList({skipped, incomplete}: Omission): ReactElement {
    return (
        <>
            {skipped.length > 0 && (
                <ul className="border-t border-edge">
                    {skipped.map(({entryId, scopeId, path, message}) => (
                        <li key={entryId} className="border-b border-rule py-2">
                            <span className="font-medium break-all">{path}</span>{" "}
                            <span className="text-ink-soft">in <ScopeLink scopeId={scopeId} /></span>
                            <span className="block text-ink-mute">{message}</span>
                        </li>
                    ))}
                </ul>
            )}
            {incomplete && (
                <Callout>This revision also changed things that you cannot see. The revert leaves them out.</Callout>
            )}
        </>
    );
}
