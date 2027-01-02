import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap} from "@/api/client";
import {mirrorRecoveriesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Status} from "@/ui/status";

import {recoveryTone} from "./mirror-state";

export function RecoveryList({enabled}: {readonly enabled: boolean}): ReactElement {
    const {id, slug} = useWorkspace();
    const {data, error, refetch} = useQuery(mirrorRecoveriesQuery(id));
    const [planning, setPlanning] = useState(false);
    const recoveries = data?.items ?? [];

    return (
        <Section
            title="Recovery"
            note={"Rebuild an empty workspace from the repository. The plan changes nothing, and the result is a draft "
                + "that you review and publish."
                + (enabled ? " Disable the mirror to plan a recovery." : "")}
            actions={<Button disabled={enabled} onClick={() => setPlanning(true)}>Plan a recovery</Button>}
        >
            {error !== null && data === undefined && <Failure error={error} subject="recoveries" retry={refetch} />}
            {recoveries.length > 0 && (
                <Ledger label="Recoveries" columns={["Started", "Commit", "Kind", "State"]}>
                    {recoveries.map(recovery => (
                        <tr key={recovery.id}>
                            <Cell>
                                <Link
                                    to="/$workspace/mirror-recoveries/$recoveryId"
                                    params={{workspace: slug, recoveryId: recovery.id}}
                                    search={previous => ({env: previous.env})}
                                    className="font-medium underline"
                                >
                                    <Moment at={recovery.createdAt} />
                                </Link>
                            </Cell>
                            <Cell label="Commit">
                                <span className="font-mono text-code">{recovery.commit?.slice(0, 12) ?? "Not read"}</span>
                            </Cell>
                            <Cell label="Kind">{recovery.dryRun ? "Plan" : "Recovery"}</Cell>
                            <Cell label="State">
                                <Status tone={recoveryTone(recovery.state)}><span className="capitalize">{recovery.state}</span></Status>
                            </Cell>
                        </tr>
                    ))}
                </Ledger>
            )}
            {planning && <PlanDialog onClose={() => setPlanning(false)} />}
        </Section>
    );
}

function PlanDialog({onClose}: {readonly onClose: () => void}): ReactElement {
    const {id, slug} = useWorkspace();
    const [commit, setCommitText] = useState("");
    const client = useQueryClient();
    const navigate = useNavigate();
    const valid: boolean = commit === "" || /^([0-9a-f]{40}|[0-9a-f]{64})$/.test(commit);

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/mirror-recoveries", {
            params: {path: {workspaceId: id}},
            body: {dryRun: true, ...(commit === "" ? {} : {commit})},
        })),
        onSuccess: async recovery => {
            await client.invalidateQueries({queryKey: [id, "mirror_recovery"]});

            onClose();

            await navigate({
                to: "/$workspace/mirror-recoveries/$recoveryId",
                params: {workspace: slug, recoveryId: recovery.id},
                search: previous => ({env: previous.env}),
            });
        },
    });

    return (
        <Dialog open title="Plan a recovery" onClose={onClose}>
            <Form
                action="Plan recovery"
                busy={mutation.isPending}
                blocked={!valid}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p>
                    Runtime reads and checks one commit and lists what it would create. The workspace must have no
                    revision, group, application, or template.
                </p>
                <Field
                    label="Commit"
                    hint="The complete hash of an earlier state. Leave empty for the end of the branch."
                    error={valid ? undefined : "Enter a complete commit hash."}
                >
                    {links => (
                        <Input
                            {...links}
                            code
                            value={commit}
                            onChange={event => setCommitText(event.target.value.trim())}
                        />
                    )}
                </Field>
            </Form>
        </Dialog>
    );
}
