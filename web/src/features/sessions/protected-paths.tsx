import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import type {FormEvent, ReactElement} from "react";
import {useState} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {instanceProtectedPathsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Input} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Status} from "@/ui/status";

import {explainSession} from "./session-text";

type Protection = Schema<"EffectiveProtectedPath">;

interface Props {
    readonly instance: Schema<"Instance">;
}

const SETTINGS: Schema<"PolicySettings"> = {
    mandatory: true,
    approvals: 0,
    separateAuthors: false,
    separatePublisher: false,
};

/** The paths that templates and policies protect, and the controls an administrator uses to change them. */
export function ProtectedPaths({instance}: Props): ReactElement | null {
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

    if (items.length === 0 && !canManage) {
        return null;
    }

    function describe(item: Protection, index: number): string {
        const place: string = item.volume === ""
            ? "Live directory"
            : item.volume === "*"
                ? "Live directory and volumes"
                : `Volume ${item.volume}`;

        return `${place}: ${item.path === "." || item.path === "" ? "the whole place" : item.path} (${index + 1})`;
    }

    function submit(event: FormEvent<HTMLFormElement>): void {
        event.preventDefault();
        create.mutate();
    }

    const failure = create.error ?? remove.error;

    return (
        <section aria-label="Protected paths" className="mb-4 rounded-sm bg-sunk px-3 py-2.5">
            <div className="flex flex-wrap items-start gap-x-4 gap-y-1">
                <div className="flex min-w-0 flex-1 basis-64 gap-2">
                    <Icon name="lock" className="mt-[3px] text-ink-soft" />
                    <div className="min-w-0">
                        <p className="font-medium">Protected paths</p>
                        <p className="max-w-3xl text-ink-soft">
                            People who may not reveal secrets where a rule is set cannot read or change these paths.
                            Templates protect their settings, volumes, and declared paths. Policies add the others.
                        </p>
                    </div>
                </div>
            </div>
            {items.length > 0 && (
                <ul className="mt-2 grid gap-1.5 border-t border-rule pt-2">
                    {items.map((item, index) => (
                        <li key={item.policyId ?? `${item.volume}:${item.path}:${item.source}`}
                            className="flex flex-wrap items-center gap-x-2 gap-y-1 text-code">
                            <span className="font-mono break-all">{describe(item, index)}</span>
                            <Status tone={item.policyId === undefined ? "idle" : "warning"}>
                                {item.policyId === undefined ? "Template" : "Policy"}
                            </Status>
                            <span className="min-w-0 flex-1 break-words text-note text-ink-mute">
                                {item.source}{item.lifted && ", which does not restrict you"}
                            </span>
                            {canManage && item.policyId !== undefined && (
                                <Button
                                    small
                                    tone="quiet"
                                    aria-label={
                                        `Remove protection for ${item.path === "." ? "the whole place" : item.path}`
                                    }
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
                        ? "An administration policy requires approval. Make this change under Policies to propose it."
                        : `${explainSession(failure).title}: ${explainSession(failure).detail}`}
                </p>
            )}
        </section>
    );
}
