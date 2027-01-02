import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {versionQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Snippet} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Select} from "@/ui/field";
import {Moment} from "@/ui/moment";

const LIFETIMES: readonly (readonly [number, string])[] = [[60, "1 hour"], [1440, "1 day"], [10_080, "7 days"]];

function isLoopback(hostname: string): boolean {
    return ["localhost", "127.0.0.1", "[::1]"].includes(hostname);
}

/**
 * Mirrors the agent in `deploy/compose.yaml`. Root manages files that containers create as other users, and host
 * networking lets readiness checks reach the ports applications publish.
 */
function composeCommand(server: string, token: string, image: string): string {
    return [
        "sudo install -d -m 0700 /var/lib/vontask-agent",
        "",
        "sudo docker run -d --name vontask-agent --restart unless-stopped --network host --user 0:0 \\",
        "  --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER \\",
        "  --security-opt no-new-privileges:true \\",
        "  -v /var/run/docker.sock:/var/run/docker.sock \\",
        "  -v /var/lib/vontask-agent:/var/lib/vontask-agent \\",
        `  -e RUNTIME_SERVER_URL=${server} \\`,
        `  -e RUNTIME_ENROLMENT_TOKEN=${token} \\`,
        "  -e RUNTIME_DATA_DIRECTORY=/var/lib/vontask-agent \\",
        "  -e RUNTIME_PROBE_ADDRESS=127.0.0.1 \\",
        "  -e RUNTIME_AGENT_NAME=\"$(hostname)\" \\",
        `  ${image}`,
    ].join("\n");
}

export function EnrolmentDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const {id} = useWorkspace();
    const [name, setAgentName] = useState("");
    const [lifetime, setTokenLifetime] = useState(60);
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/enrolments", {
            params: {path: {workspaceId: id}},
            body: {lifetimeMinutes: lifetime, ...(name.trim() === "" ? {} : {name: name.trim()})},
        })),
        // The response holds a credential, so it is dropped as soon as the dialog closes.
        gcTime: 0,
        onSuccess: () => client.invalidateQueries({queryKey: [id, "enrolment"]}),
    });

    if (mutation.data !== undefined) {
        return <EnrolmentCommand created={mutation.data} onClose={onClose} />;
    }

    return (
        <Dialog
            open
            title="Add a machine"
            summary="Creates a token that one machine can use once to join this workspace."
            onClose={onClose}
        >
            <Form
                action="Create setup token"
                busy={mutation.isPending}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Machine name" hint="Leave empty to use the machine's hostname.">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            maxLength={100}
                            value={name}
                            onChange={event => setAgentName(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Setup token is valid for">
                    {links => (
                        <Select
                            {...links}
                            value={lifetime}
                            onChange={event => setTokenLifetime(Number(event.target.value))}
                        >
                            {LIFETIMES.map(([minutes, label]) => (
                                <option key={minutes} value={minutes}>{label}</option>
                            ))}
                        </Select>
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}

interface CommandProps {
    readonly created: Schema<"EnrolmentCreated">;
    readonly onClose: () => void;
}

function EnrolmentCommand({created, onClose}: CommandProps): ReactElement {
    const {data: build} = useQuery(versionQuery);
    const image = `ghcr.io/vontask/runtime-agent:${build?.version ?? "latest"}`;

    return (
        <Dialog
            open
            wide
            title="Run this on the machine"
            summary="It needs Linux and Docker. The agent connects out to Runtime, so no inbound port has to be opened."
            onClose={onClose}
        >
            <div className="grid grid-cols-[minmax(0,1fr)] gap-4 overflow-y-auto px-5 pt-1 pb-5">
                <Snippet value={composeCommand(created.serverUrl, created.token, image)} label="Copy command" />
                {isLoopback(new URL(created.serverUrl).hostname) && (
                    <p className="text-warn">
                        The address {created.serverUrl} works only on this machine. For any other, replace it with an
                        address that machine can reach.
                    </p>
                )}
                <p className="text-ink-soft">
                    The setup token is shown only now. It expires{" "}
                    <Moment at={created.enrolment.expiresAt} /> and works once.
                    The machine appears in the list as soon as it connects.
                </p>
            </div>
            <footer className="flex justify-end border-t border-rule px-5 py-3">
                <Button tone="primary" onClick={onClose}>Done</Button>
            </footer>
        </Dialog>
    );
}
