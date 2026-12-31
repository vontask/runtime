import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {approvalQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Item, Menu} from "@/ui/menu";
import {Failure, Pending, Refusal} from "@/ui/notice";
import {Section} from "@/ui/page";

import {ApproveDialog, OverrideDialog, RejectDialog} from "./decision-dialogs";
import {DecisionList} from "./decision-list";
import {useDirectory} from "./directory";
import {RequirementList} from "./requirement-list";
import {
    awaitsAnother,
    findBarrier,
    findLapses,
    hasMoved,
    identifyPerson,
    listApprovers,
    listDemands,
    listUnmet,
    readDigests,
    type Barrier,
    type Digests,
} from "./standing";
import {BarrierNote, LapseNote, MovedNote} from "./standing-note";

type Approval = Schema<"DeploymentApproval">;

interface SectionProps {
    readonly deployment: Schema<"Deployment">;
}

/** Shows nothing for a deployment that never needed an approval, so an ungoverned rollout looks as it always did. */
export function DeploymentApproval({deployment}: SectionProps): ReactElement | null {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(approvalQuery(id, deployment.id));
    const waiting: boolean = deployment.state === "awaiting_approval";

    if (waiting && error !== null) {
        return <Failure error={error} subject="the approval" retry={refetch} />;
    }

    if (data === undefined) {
        return waiting ? <div className="mt-6"><Pending rows={2} /></div> : null;
    }

    if (waiting) {
        return <div className="mt-6"><WaitingApproval key={deployment.id} deployment={deployment} approval={data} /></div>;
    }

    if (data.decisions.length === 0) {
        return null;
    }

    return (
        <Section title="Approval">
            <DecisionList decisions={data.decisions} lapses={new Map()} />
        </Section>
    );
}

interface WaitingProps extends SectionProps {
    readonly approval: Approval;
}

type Question = "approve" | "reject" | "override";

function WaitingApproval({deployment, approval}: WaitingProps): ReactElement {
    const {id, principal, can} = useWorkspace();
    const {names} = useDirectory();
    const {readiness, decisions} = approval;
    const [question, setQuestion] = useState<Question>();
    // Fixed when the page opens, so an approval never covers a state that the reader has not seen.
    const [reviewed, setReviewedDigests] = useState<Digests | undefined>(() => readDigests(readiness));
    const client = useQueryClient();
    const {id: deploymentId, applicationId, environmentId, author} = deployment;
    const place = {scopeId: applicationId, environmentId};
    const authors = new Set(author.id === undefined ? [] : [author.id]);
    const permitted: boolean = can("proposal.review", place);
    const person: string = identifyPerson(principal);
    const barrier: Barrier | undefined = findBarrier(readiness, decisions, {person, authors, permitted});
    const digests: Digests | undefined = reviewed ?? readDigests(readiness);
    const moved: boolean = hasMoved(reviewed, readiness);
    const deployer: boolean = can("deployment.create", place);
    const unmet = listUnmet(readiness);
    const demands = listDemands(readiness);
    const matter = {kind: "deployment", id: deploymentId} as const;

    const launch = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/deployments/{deploymentId}/start", {
            params: {path: {workspaceId: id, deploymentId}},
        })),
        onSettled: () => client.invalidateQueries({queryKey: [id, "deployment"]}),
    });

    function close(): void {
        setQuestion(undefined);
    }

    return (
        <Section
            title="Approval"
            note={describeNext(readiness.ready, deployer)}
            actions={(
                <>
                    {deployer && unmet.length > 0 && can("governance.override", place) && (
                        <Menu trigger={<Button icon="more" aria-label="Approval actions" />}>
                            <Item icon="warning" danger onSelect={() => setQuestion("override")}>
                                Emergency override
                            </Item>
                        </Menu>
                    )}
                    {permitted && !authors.has(person) && (
                        <Button onClick={() => setQuestion("reject")}>Reject</Button>
                    )}
                    {barrier === undefined && unmet.length > 0 && !moved && (
                        <Button tone="primary" onClick={() => setQuestion("approve")}>Approve</Button>
                    )}
                    {readiness.ready && deployer && (
                        <Button tone="primary" icon="start" busy={launch.isPending} onClick={() => launch.mutate()}>
                            Start rollout
                        </Button>
                    )}
                </>
            )}
        >
            <Refusal error={launch.error} />
            <LapseNote decisions={decisions} readiness={readiness} />
            {moved && barrier === undefined && (
                <MovedNote kind="deployment" onAccept={() => setReviewedDigests(readDigests(readiness))} />
            )}
            {demands.length > 0 && (
                <RequirementList
                    requirements={demands}
                    names={names}
                    approvers={listApprovers(decisions, readiness).size}
                />
            )}
            {awaitsAnother(readiness) && deployer
                ? <p className="mt-2 text-ink-soft">You approved this, so somebody else has to start it.</p>
                : <BarrierNote barrier={barrier} />}
            {decisions.length > 0 && (
                <div className="mt-6">
                    <h3 className="mb-1.5 font-medium">Decisions</h3>
                    <DecisionList decisions={decisions} lapses={findLapses(decisions, readiness)} />
                </div>
            )}
            {question === "approve" && digests !== undefined && (
                <ApproveDialog matter={matter} digests={digests} onClose={close} />
            )}
            {question === "reject" && <RejectDialog matter={matter} onClose={close} />}
            {question === "override" && (
                <OverrideDialog
                    matter={matter}
                    requirements={unmet}
                    names={names}
                    effect="start the rollout"
                    onClose={close}
                />
            )}
        </Section>
    );
}

function describeNext(ready: boolean, deployer: boolean): string {
    if (!ready) {
        return "No instance changes until this is approved and somebody starts it.";
    }

    return deployer
        ? "Nothing more is needed. No instance changes until you start the rollout."
        : "Nothing more is needed. Somebody who may deploy here has to start the rollout.";
}
