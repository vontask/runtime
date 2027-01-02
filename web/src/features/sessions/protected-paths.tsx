import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import type {FormEvent, ReactElement} from "react";
import {useState} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {instanceProtectedPathsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog} from "@/ui/dialog";
import {Input} from "@/ui/field";
import {Status} from "@/ui/status";

import {explainSession} from "./session-text";

type Protection = Schema<"EffectiveProtectedPath">;

interface Props {
    readonly instance: Schema<"Instance">;
    readonly onClose: () => void;
}

const SETTINGS: Schema<"PolicySettings"> = {
    mandatory: true,
    approvals: 0,
    separateAuthors: false,
    separatePublisher: false,
};

function namePath({path}: Protection): string {
    return path === "." || path === "" ? "the whole place" : path;
}

/** The source names a template by its identifier, of which only the version means something to a reader. */
function describeSource({source, lifted}: Protection): string {
    const [version = ""] = /version \d+/i.exec(source) ?? [];

    return [version, lifted ? "does not restrict you" : ""].filter(Boolean).join(", ");
}

/** Without rules there is nothing to show, except to somebody who can add one. */
export function useProtection(instance: Schema<"Instance">): boolean {
    const {id} = useWorkspace();
    const {data} = useQuery(instanceProtectedPathsQuery(id, instance.id));

    return instance.permissions?.includes("policy.manage") === true || (data?.items.length ?? 0) > 0;
}

/** The paths that templates and policies protect, and the controls an administrator uses to change them. */
export function ProtectedPaths({instance, onClose}: Props): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const query = useQuery(instanceProtectedPathsQuery(id, instance.id));
    const canManage: boolean = instance.permissions?.includes("policy.manage") ?? false;
    const [path, setPath] = useState("");
    const [volume, setVolume] = useState("");
    const [note, setNote] = useState("");

    const refresh = (): Promise<unknown> => Promise.all([
        client.invalidateQueries({queryKey: ["live", id, instance.id, "protected-paths"]}),
        client.invalidateQueries({queryKey: [id, "policy"]}),
    ]);

    const create = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/policies", {
            params: {path: {workspaceId: id}},
            body: {
                kind: "protected",
                scopeId: instance.applicationId,
                path: path.trim(),
                settings: SETTINGS,
                ...(volume.trim() === "" ? {} : {volume: volume.trim()}),
                ...(note.trim() === "" ? {} : {note: note.trim()}),
            },
        })),
        onSuccess: () => {
            setPath("");
            setVolume("");
            setNote("");

            return refresh();
        },
    });

    const remove = useMutation({
        mutationFn: (policyId: string) => unwrap(api.DELETE(
            "/workspaces/{workspaceId}/policies/{policyId}",
            {params: {path: {workspaceId: id, policyId}}},
        )),
        onSuccess: refresh,
    });

    const items: readonly Protection[] = query.data?.items ?? [];

    function describe(item: Protection): string {
        const place: string = item.volume === ""
            ? "Live directory"
            : item.volume === "*"
                ? "Live directory and volumes"
                : `Volume ${item.volume}`;

        return `${place}: ${namePath(item)}`;
    }

    function submit(event: FormEvent<HTMLFormElement>): void {
        event.preventDefault();
        create.mutate();
    }

    const failure = create.error ?? remove.error;

    return (
        <Dialog
            open
            wide
            title="Protected paths"
            summary={(
                <>
                    People who may not reveal secrets where a rule is set cannot read or change these paths.
                    Templates protect their settings, volumes, and declared paths. Policies add the others.
                </>
            )}
            onClose={onClose}
        >
            <div className="overflow-y-auto px-4 pt-1 pb-4">
                {items.length > 0 && (
                    <ul className="grid gap-1.5">
                        {items.map(item => (
                            <li key={item.policyId ?? `${item.volume}:${item.path}:${item.source}`}
                                className="flex flex-wrap items-center gap-x-2 gap-y-1">
                                <span className="break-all">{describe(item)}</span>
                                <Status tone="idle">
                                    {item.policyId === undefined ? "Template" : "Policy"}
                                </Status>
                                <span className="min-w-0 flex-1 break-words text-note text-ink-mute">
                                    {describeSource(item)}
                                </span>
                                {canManage && item.policyId !== undefined && (
                                    <Button
                                        small
                                        tone="quiet"
                                        aria-label={`Remove protection for ${namePath(item)}`}
                                        busy={remove.isPending}
                                        onClick={() => {
                                            if (item.policyId !== undefined) {
                                                remove.mutate(item.policyId);
                                            }
                                        }}
                                    >
                                        Remove
                                    </Button>
                                )}
                            </li>
                        ))}
                    </ul>
                )}
                {canManage && (
                    <form onSubmit={submit} className="mt-3 grid gap-2 border-t border-rule pt-3 sm:grid-cols-[1fr_10rem_1fr_auto]">
                        <Input
                            aria-label="Path to protect"
                            placeholder="Path, such as config/*.yml"
                            value={path}
                            maxLength={1024}
                            onChange={event => setPath(event.target.value)}
                        />
                        <Input
                            aria-label="Protected volume"
                            placeholder="Volume, or everywhere"
                            value={volume}
                            maxLength={63}
                            onChange={event => setVolume(event.target.value)}
                        />
                        <Input
                            aria-label="Protection note"
                            placeholder="Why it is protected"
                            value={note}
                            maxLength={500}
                            onChange={event => setNote(event.target.value)}
                        />
                        <Button small type="submit" busy={create.isPending} disabled={path.trim() === ""}>
                            Protect path
                        </Button>
                    </form>
                )}
                {failure !== undefined && failure !== null && (
                    <p role="alert" className="mt-2 text-note text-fail">
                        {isCode(failure, "approval_required")
                            ? "A policy requires approval. Make the change under Policies to propose it."
                            : `${explainSession(failure).title}: ${explainSession(failure).detail}`}
                    </p>
                )}
            </div>
        </Dialog>
    );
}
