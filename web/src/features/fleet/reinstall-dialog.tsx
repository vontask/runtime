import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import type {ReactElement} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {describeProcedure} from "@/features/configuration/procedure-drafts";
import {useTerms} from "@/features/sessions/session-access";
import {Dialog, Form} from "@/ui/dialog";
import {Item} from "@/ui/menu";
import {useToast} from "@/ui/toast";

type Instance = Schema<"Instance">;

interface ItemProps {
    readonly instance: Instance;
    readonly onSelect: () => void;
}

/** Offers the command only where the release installs something, or where that cannot be known. */
export function ReinstallItem({instance, onSelect}: ItemProps): ReactElement | null {
    const {workload} = useTerms(instance);

    return workload !== undefined && workload.install === undefined
        ? null
        : <Item icon="deployment" note="Run its installation again" onSelect={onSelect}>Reinstall</Item>;
}

interface DialogProps {
    readonly instance: Instance;
    readonly onClose: () => void;
}

export function ReinstallDialog({instance, onClose}: DialogProps): ReactElement {
    const {id, slug} = useWorkspace();
    const {id: instanceId, name, desired} = instance;
    const {workload} = useTerms(instance);
    const volumes: readonly string[] = (workload?.volumes ?? []).map(volume => volume.name);
    const listed: string = new Intl.ListFormat("en").format(volumes);
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/instances/{instanceId}/commands", {
            params: {path: {workspaceId: id, instanceId}, header: {"Idempotency-Key": createKey()}},
            body: {action: "reinstall"},
        })),
        onSuccess: ({id: operationId}) => {
            announce(`Reinstall queued for ${name}`);
            onClose();

            void navigate({
                to: "/$workspace/operations/$operationId",
                params: {workspace: slug, operationId},
                search: previous => ({env: previous.env}),
            });
        },
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "operation"]}),
        ]),
    });

    const facts: readonly (readonly [string, string])[] = [
        [
            "Replaced",
            "Every file that the installation produced. Changes that the application or somebody else made to these "
                + "files are overwritten.",
        ],
        [
            "Kept",
            `${volumes.length === 0 ? "Volumes" : `The ${volumes.length === 1 ? "volume" : "volumes"} ${listed}`}, `
                + "and every file that the application or somebody else added.",
        ],
        ["Written again", "The files of the release, which take precedence over installed ones."],
    ];

    return (
        <Dialog open title={`Reinstall ${name}?`} onClose={onClose}>
            <Form
                action="Reinstall"
                tone="danger"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    The installation of its current release runs again in an empty directory.
                    {workload?.install !== undefined && (
                        <span className="block break-words text-ink-soft">{describeProcedure(workload.install)}.</span>
                    )}
                </p>
                <dl className="border-t border-edge">
                    {facts.map(([term, detail]) => (
                        <div
                            key={term}
                            className="grid gap-x-4 border-b border-rule py-2 sm:grid-cols-[7rem_minmax(0,1fr)]"
                        >
                            <dt className="font-medium">{term}</dt>
                            <dd className="break-words text-ink-soft">{detail}</dd>
                        </div>
                    ))}
                </dl>
                <p className="text-ink-soft">
                    {desired.running
                        ? "The application keeps running during the installation. It then stops while its files are "
                            + "exchanged, and starts again."
                        : "The application is stopped and stays stopped."}
                    {" If the installation fails, the instance keeps the files that it has now."}
                </p>
            </Form>
        </Dialog>
    );
}
