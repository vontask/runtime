import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {agentsQuery} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input, Textarea} from "@/ui/field";
import {Callout} from "@/ui/notice";

interface DialogProps {
    readonly node: ScopeNode;
    readonly environment: Environment;
    readonly target: Schema<"Target"> | undefined;
    readonly onClose: () => void;
}

/** Reads one `key=value` on each line. Returns undefined when a line has no key or no equals sign. */
export function parseLabels(text: string): Record<string, string> | undefined {
    const labels: Record<string, string> = {};

    for (const line of text.split("\n").map(item => item.trim())) {
        const equals: number = line.indexOf("=");

        if (line === "") {
            continue;
        }

        if (equals < 1) {
            return undefined;
        }

        labels[line.slice(0, equals).trim()] = line.slice(equals + 1).trim();
    }

    return labels;
}

export function TargetDialog({node, environment, target, onClose}: DialogProps): ReactElement {
    const {id, holds} = useWorkspace();
    const {scope} = node;
    const [replicas, setReplicaText] = useState(String(target?.replicas ?? 1));
    const [provider, setProviderName] = useState(target?.provider ?? "docker");
    const [unavailable, setUnavailableText] = useState(String(target?.maxUnavailable ?? 1));

    const [selector, setSelectorText] = useState(
        Object.entries(target?.labels ?? {}).map(([key, value]) => `${key}=${value}`).join("\n"),
    );

    const agents = useQuery({...agentsQuery(id), enabled: holds("agent.read")});
    const providers = [...new Set((agents.data ?? []).flatMap(agent => agent.providers.map(item => item.name)))];
    const labels: Record<string, string> | undefined = parseLabels(selector);
    const wanted: number = Number.parseInt(replicas, 10);
    const removed: number = (target?.replicas ?? 0) - wanted;
    const client = useQueryClient();

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT("/workspaces/{workspaceId}/applications/{scopeId}/targets/{environmentId}", {
            params: {path: {workspaceId: id, scopeId: scope.id, environmentId: environment.id}},
            body: {
                replicas: wanted,
                provider: provider.trim(),
                labels: labels ?? {},
                maxUnavailable: Number.parseInt(unavailable, 10),
            },
        })),
        onSuccess: async () => {
            await client.invalidateQueries({queryKey: [id]});

            onClose();
        },
    });

    return (
        <Dialog open title={`${scope.name} in ${environment.name}`} onClose={onClose}>
            <Form
                action={target === undefined ? "Set up" : "Save"}
                busy={mutation.isPending}
                blocked={Number.isNaN(wanted) || provider.trim() === "" || labels === undefined || unavailable === ""}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <Field label="Instances" hint="Copies to keep running, from 0 to 1000.">
                    {links => (
                        <Input
                            {...links}
                            autoFocus
                            required
                            type="number"
                            min={0}
                            max={1000}
                            className="max-w-32"
                            value={replicas}
                            onChange={event => setReplicaText(event.target.value)}
                        />
                    )}
                </Field>
                {removed > 0 && (
                    <Callout tone="warning">
                        {removed === 1 ? "1 instance" : `${removed} instances`} will stop and be removed. Their files
                        move to the machine&apos;s retention directory.
                    </Callout>
                )}
                <Field
                    label="Provider"
                    hint={providers.length > 0
                        ? `The agents in this workspace offer ${providers.join(", ")}.`
                        : "The docker provider runs containers. The files provider only maintains files."}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            required
                            maxLength={63}
                            list="target-providers"
                            value={provider}
                            onChange={event => setProviderName(event.target.value)}
                        />
                    )}
                </Field>
                <datalist id="target-providers">{providers.map(name => <option key={name} value={name} />)}</datalist>
                <Field
                    label="Machine labels"
                    hint="Only machines with every label are used. Leave empty to allow any machine."
                    error={labels === undefined ? "Write each label as key=value on its own line." : undefined}
                >
                    {links => (
                        <Textarea
                            {...links}
                            code
                            rows={2}
                            placeholder="region=sydney"
                            value={selector}
                            onChange={event => setSelectorText(event.target.value)}
                        />
                    )}
                </Field>
                <Field label="Unavailable during a deployment" hint="How many instances may be down at once.">
                    {links => (
                        <Input
                            {...links}
                            required
                            type="number"
                            min={1}
                            className="max-w-32"
                            value={unavailable}
                            onChange={event => setUnavailableText(event.target.value)}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
