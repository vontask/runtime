import {useQuery} from "@tanstack/react-query";
import {Link, useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {workflowsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ScopeLink} from "@/features/fleet/scope-link";
import {useAddress} from "@/features/loop/address";
import {describePath} from "@/features/scopes/place-field";
import {Button} from "@/ui/button";
import {DataTable, type Column} from "@/ui/data-table";
import {Choice, type ChoiceOption} from "@/ui/field";
import {Divider, Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Page} from "@/ui/page";
import {Status} from "@/ui/status";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {DeleteDialog, StartDialog} from "./confirm-dialogs";
import {WorkflowDialog} from "./workflow-dialog";
import {describeSteps} from "./workflow-text";

type Workflow = Schema<"Workflow">;
type StateFilter = "all" | "enabled" | "paused";

const STATES: readonly ChoiceOption<StateFilter>[] = [
    {value: "all", label: "All"},
    {value: "enabled", label: "Enabled"},
    {value: "paused", label: "Paused"},
];

interface Question {
    readonly kind: "create" | "start" | "edit" | "delete";
    readonly workflow?: Workflow;
}

export function WorkflowsPage(): ReactElement {
    const {id, slug, name, findScope, can} = useWorkspace();
    const {data: workflows, error, refetch} = useQuery(workflowsQuery(id));
    const [question, setQuestion] = useState<Question>();
    const [{search = "", state}, updateAddress] = useAddress();
    const navigate = useNavigate();
    const filter: StateFilter = STATES.find(({value}) => value === state)?.value ?? "all";
    const text: string = search.trim().toLowerCase();

    const shown: readonly Workflow[] = (workflows ?? []).filter(workflow => (
        (filter === "all" || workflow.enabled === (filter === "enabled"))
        && `${workflow.name} ${workflow.description ?? ""}`.toLowerCase().includes(text)
    ));

    function namePlace({scopeId}: Workflow): string {
        const node = findScope(scopeId);

        return node === undefined ? "" : describePath(node, name);
    }

    const columns: readonly Column<Workflow>[] = [
        {
            key: "name",
            label: "Workflow",
            sort: workflow => workflow.name,
            render: workflow => (
                <>
                    <Link
                        data-resource
                        to="/$workspace/workflows/$workflowId"
                        params={{workspace: slug, workflowId: workflow.id}}
                        search={previous => ({env: previous.env})}
                        className="font-medium decoration-edge underline-offset-3 hover:underline"
                    >
                        {workflow.name}
                    </Link>
                    {workflow.description !== undefined && workflow.description !== "" && (
                        <span className="line-clamp-1 max-w-md text-note text-ink-mute">{workflow.description}</span>
                    )}
                </>
            ),
        },
        {
            key: "state",
            label: "State",
            sort: ({enabled}) => enabled ? "Enabled" : "Paused",
            render: ({enabled}) => (
                <Status tone={enabled ? "settled" : "idle"}>{enabled ? "Enabled" : "Paused"}</Status>
            ),
        },
        {
            key: "steps",
            label: "Steps",
            above: "lg",
            render: ({steps}) => <span className="line-clamp-2 max-w-md break-words">{describeSteps(steps)}</span>,
        },
        {
            key: "place",
            label: "Managed in",
            sort: namePlace,
            render: ({scopeId}) => <ScopeLink scopeId={scopeId} />,
        },
        {
            key: "updated",
            label: "Updated",
            above: "md",
            sort: ({updatedAt}) => updatedAt,
            render: ({updatedAt}) => <Moment at={updatedAt} />,
        },
    ];

    function drawMenu(workflow: Workflow): ReactElement {
        const permitted: boolean = can("schedule.manage", {scopeId: workflow.scopeId});

        return (
            <>
                <Item
                    onSelect={() => void navigate({
                        to: "/$workspace/workflows/$workflowId",
                        params: {workspace: slug, workflowId: workflow.id},
                        search: previous => ({env: previous.env}),
                    })}
                >
                    Open
                </Item>
                {permitted && (
                    <>
                        <Item
                            icon="start"
                            disabled={!workflow.enabled}
                            note={workflow.enabled ? undefined : "Paused workflows cannot run."}
                            onSelect={() => setQuestion({kind: "start", workflow})}
                        >
                            Run now
                        </Item>
                        <Item icon="draft" onSelect={() => setQuestion({kind: "edit", workflow})}>Edit</Item>
                        <Divider />
                        <Item icon="remove" danger onSelect={() => setQuestion({kind: "delete", workflow})}>
                            Delete
                        </Item>
                    </>
                )}
            </>
        );
    }

    const creation: ReactElement = (
        <Button tone="primary" icon="add" onClick={() => setQuestion({kind: "create"})}>New workflow</Button>
    );

    const close = (): void => setQuestion(undefined);

    return (
        <Page
            title="Workflows"
            summary="Steps that run in order on many instances, such as a nightly restart with a backup."
            actions={workflows !== undefined && workflows.length > 0 && creation}
        >
            {error !== null && <Failure error={error} subject="workflows" retry={refetch} />}
            {workflows === undefined && error === null && <Pending />}
            {workflows?.length === 0 && (
                <Empty title="No workflows yet" action={creation}>
                    Create one to run the same steps by hand or on a schedule. Each run shows how every instance fared.
                </Empty>
            )}
            {workflows !== undefined && workflows.length > 0 && (
                <>
                    <Toolbar label="Workflow filters">
                        <SearchField
                            label="Search workflows"
                            value={search}
                            onChange={value => updateAddress({search: value})}
                        />
                        <Choice
                            label="State"
                            value={filter}
                            options={STATES}
                            onChange={value => updateAddress({state: value === "all" ? undefined : value})}
                        />
                    </Toolbar>
                    {shown.length === 0
                        ? (
                            <p className="py-3 text-ink-mute">
                                No workflow matches.{" "}
                                <button
                                    type="button"
                                    className="text-ink underline decoration-edge underline-offset-3"
                                    onClick={() => updateAddress({search: undefined, state: undefined})}
                                >
                                    Clear the filters
                                </button>
                            </p>
                        )
                        : (
                            <DataTable
                                label="Workflows"
                                rows={shown}
                                columns={columns}
                                identify={workflow => workflow.id}
                                describe={workflow => workflow.name}
                                order="name"
                                menu={drawMenu}
                            />
                        )}
                </>
            )}
            {question?.kind === "create" && <WorkflowDialog onClose={close} />}
            {question?.kind === "edit" && question.workflow !== undefined && (
                <WorkflowDialog workflow={question.workflow} onClose={close} />
            )}
            {question?.kind === "start" && question.workflow !== undefined && (
                <StartDialog workflow={question.workflow} onClose={close} />
            )}
            {question?.kind === "delete" && question.workflow !== undefined && (
                <DeleteDialog workflow={question.workflow} onClose={close} />
            )}
        </Page>
    );
}
