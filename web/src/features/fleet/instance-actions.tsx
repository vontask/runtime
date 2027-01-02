import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {api, createKey, unwrap, type Schema} from "@/api/client";
import {useWorkspace} from "@/app/workspace";
import {IncludeDialog} from "@/features/groups/include-dialog";
import {HooksDialog} from "@/features/hooks/hooks-dialog";
import {AccessDialog} from "@/features/settings/instance-access";
import {Dialog, Form} from "@/ui/dialog";
import {Divider, Item} from "@/ui/menu";
import {useToast} from "@/ui/toast";

import {HoldDialog} from "./holds";
import {ReinstallDialog, ReinstallItem} from "./reinstall-dialog";

type Instance = Schema<"Instance">;

export type PowerAction = "start" | "stop" | "restart";

type DialogKind = "stop" | "restart" | "reinstall" | "include" | "access" | "hold" | "hooks";

const VERBS: Readonly<Record<PowerAction, string>> = {start: "Start", stop: "Stop", restart: "Restart"};

/** Why the server would refuse every command for the process. Undefined where it accepts them. */
export function explainPower({agentId}: Instance): string | undefined {
    return agentId === undefined ? "Waiting for a machine" : undefined;
}

/** What the reader may do with one instance. A removed instance and files without a process have no power actions. */
export interface InstanceRights {
    readonly power: boolean;
    readonly console: boolean;
    readonly files: boolean;
    readonly backups: boolean;
    readonly access: boolean;
}

export function useInstanceRights(): (instance: Instance) => InstanceRights {
    const {can} = useWorkspace();

    return ({id: instanceId, applicationId, environmentId, desired, observed}) => {
        const place = {scopeId: applicationId, environmentId, instanceId};
        const managed: boolean = observed.state === "managed";

        return {
            power: !desired.removed && !managed && can("instance.control", place),
            console: !desired.removed && !managed && can("console.read", place),
            files: !desired.removed && can("file.read", place),
            backups: can("backup.read", place),
            access: !desired.removed && can("access.manage", place),
        };
    };
}

interface Actions {
    /** The entries of an instance's menu, or nothing where the reader may do nothing. */
    readonly menu: (instance: Instance) => ReactNode;
    /** Starts at once. Stopping and restarting ask first. */
    readonly run: (instance: Instance, action: PowerAction) => void;
    /** Place it once beside the list. A menu unmounts its entries when it closes, so they cannot hold a dialog. */
    readonly dialogs: ReactNode;
}

/** One set of actions for a row, its context menu, and the page of an instance. */
export function useInstanceActions(linked: boolean): Actions {
    const {id, slug, holds} = useWorkspace();
    const [opened, setOpenDialog] = useState<{readonly kind: DialogKind; readonly instance: Instance}>();
    const findRights = useInstanceRights();
    const navigate = useNavigate();
    const client = useQueryClient();
    const announce = useToast();
    const includable: boolean = holds("group.manage");

    const mutation = useMutation({
        mutationFn: ({instance, action}: {readonly instance: Instance; readonly action: PowerAction}) => unwrap(
            api.POST("/workspaces/{workspaceId}/instances/{instanceId}/commands", {
                params: {
                    path: {workspaceId: id, instanceId: instance.id},
                    header: {"Idempotency-Key": createKey()},
                },
                body: {action},
            }),
        ),
        onSuccess: (_, {instance, action}) => {
            setOpenDialog(undefined);

            announce(`${VERBS[action]} queued for ${instance.name}`);
        },
        onError: (error, {action}) => action === "start" && announce(error.message, true),
        onSettled: () => Promise.all([
            client.invalidateQueries({queryKey: [id, "instance"]}),
            client.invalidateQueries({queryKey: [id, "operation"]}),
        ]),
    });

    function close(): void {
        setOpenDialog(undefined);

        mutation.reset();
    }

    function run(instance: Instance, action: PowerAction): void {
        if (action === "start") {
            mutation.mutate({instance, action});
        } else {
            setOpenDialog({kind: action, instance});
        }
    }

    function openView(instance: Instance, view: string): void {
        void navigate({
            to: "/$workspace/instances/$instanceId/$view",
            params: {workspace: slug, instanceId: instance.id, view},
            search: previous => ({env: previous.env}),
        });
    }

    function openBackups({id: instanceId}: Instance): void {
        void navigate({
            to: "/$workspace/backups",
            params: {workspace: slug},
            search: previous => ({env: previous.env, item: instanceId}),
        });
    }

    function menu(instance: Instance): ReactNode {
        const {power, backups, access, ...rights} = findRights(instance);
        const {desired} = instance;
        const console: boolean = linked && rights.console;
        const files: boolean = linked && rights.files;
        const readable: boolean = console || files || backups;
        const reason: string | undefined = explainPower(instance);
        const blocked: boolean = reason !== undefined;
        const shared: boolean = access || (includable && !desired.removed);

        if (!power && !readable && !shared) {
            return null;
        }

        return (
            <>
                {console && <Item icon="console" onSelect={() => openView(instance, "console")}>Console</Item>}
                {files && <Item icon="folder" onSelect={() => openView(instance, "files")}>Files</Item>}
                {backups && <Item icon="archive" onSelect={() => openBackups(instance)}>Backups</Item>}
                {power && readable && <Divider />}
                {power && !desired.running && (
                    <Item icon="start" disabled={blocked} note={reason} onSelect={() => run(instance, "start")}>
                        Start
                    </Item>
                )}
                {power && desired.running && (
                    <>
                        <Item
                            icon="restart"
                            disabled={blocked}
                            note={reason}
                            onSelect={() => run(instance, "restart")}
                        >
                            Restart
                        </Item>
                        <Item icon="stop" disabled={blocked} note={reason} onSelect={() => run(instance, "stop")}>
                            Stop
                        </Item>
                        <Divider />
                        <Item
                            icon="run-hooks"
                            disabled={blocked}
                            note={reason}
                            onSelect={() => setOpenDialog({kind: "hooks", instance})}
                        >
                            Run hooks
                        </Item>
                    </>
                )}
                {power && !blocked && desired.releaseId !== undefined && (
                    <ReinstallItem
                        instance={instance}
                        onSelect={() => setOpenDialog({kind: "reinstall", instance})}
                    />
                )}
                {power && (
                    <Item
                        icon="hold"
                        note="Keep it stopped until released"
                        onSelect={() => setOpenDialog({kind: "hold", instance})}
                    >
                        Hold
                    </Item>
                )}
                {shared && (power || readable) && <Divider />}
                {includable && (
                    <Item
                        icon="link"
                        note="Settings stay as they are"
                        onSelect={() => setOpenDialog({kind: "include", instance})}
                    >
                        Add to group
                    </Item>
                )}
                {access && (
                    <Item icon="member" onSelect={() => setOpenDialog({kind: "access", instance})}>Give access</Item>
                )}
            </>
        );
    }

    function drawDialog(kind: DialogKind, instance: Instance): ReactElement {
        switch (kind) {
            case "hooks":
                return <HooksDialog instance={instance} onClose={close} />;
            case "reinstall":
                return <ReinstallDialog instance={instance} onClose={close} />;
            case "include":
                return <IncludeDialog subject={{kind: "instances", items: [instance]}} onClose={close} />;
            case "access":
                return <AccessDialog instance={instance} onClose={close} />;
            case "hold":
                return (
                    <HoldDialog
                        target={{
                            kind: "instance",
                            id: instance.id,
                            name: instance.name,
                            scopeId: instance.applicationId,
                            environmentId: instance.environmentId,
                        }}
                        activeHolds={instance.holds ?? []}
                        onClose={close}
                    />
                );
            case "stop":
            case "restart":
                return (
                    <PowerDialog
                        instance={instance}
                        action={kind}
                        busy={mutation.isPending}
                        error={mutation.error}
                        onConfirm={() => mutation.mutate({instance, action: kind})}
                        onClose={close}
                    />
                );
        }
    }

    return {menu, run, dialogs: opened === undefined ? null : drawDialog(opened.kind, opened.instance)};
}

interface PowerProps {
    readonly instance: Instance;
    readonly action: "stop" | "restart";
    readonly busy: boolean;
    readonly error: unknown;
    readonly onConfirm: () => void;
    readonly onClose: () => void;
}

function PowerDialog({instance, action, busy, error, onConfirm, onClose}: PowerProps): ReactElement {
    const {findScope, findEnvironment} = useWorkspace();
    const {name, applicationId, environmentId} = instance;

    return (
        <Dialog open title={`${VERBS[action]} ${name}?`} onClose={onClose}>
            <Form
                action={VERBS[action]}
                tone={action === "stop" ? "danger" : "primary"}
                busy={busy}
                error={error}
                onSubmit={onConfirm}
                onCancel={onClose}
            >
                <p>
                    {findScope(applicationId)?.scope.name} in {findEnvironment(environmentId)?.name} loses this
                    instance {action === "stop"
                        ? "until someone starts it again. Its files stay where they are."
                        : "while it restarts."}
                </p>
            </Form>
        </Dialog>
    );
}
