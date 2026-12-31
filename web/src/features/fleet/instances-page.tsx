import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {instancesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Choice, Input} from "@/ui/field";
import {Page} from "@/ui/page";

import {assessInstance, needsAttention} from "./condition";
import {InstanceTable} from "./instance-table";
import {InstanceTabs} from "./instance-tabs";

type HealthFilter = "any" | "attention" | "stopped";

const FILTERS: readonly {readonly value: HealthFilter; readonly label: string}[] = [
    {value: "any", label: "All"},
    {value: "attention", label: "Needs attention"},
    {value: "stopped", label: "Stopped"},
];

export function InstancesPage(): ReactElement {
    const {id, environment, findScope} = useWorkspace();
    const [health, setHealthFilter] = useState<HealthFilter>("any");
    const [text, setSearchText] = useState("");
    const query = useQuery(instancesQuery(id, {environmentId: environment?.id}));
    const needle: string = text.trim().toLowerCase();

    const matches: readonly Schema<"Instance">[] | undefined = query.data?.filter(instance => {
        const {tone} = assessInstance(instance);
        const application: string = findScope(instance.applicationId)?.scope.name ?? "";

        return (health === "any" || (health === "attention" ? needsAttention(tone) : tone === "idle"))
            && `${application} ${instance.name}`.toLowerCase().includes(needle);
    });

    return (
        <Page title="Instances" tabs={<InstanceTabs current="instances" />}>
            {(query.data?.length ?? 0) > 0 && (
                <div className="mb-3 flex flex-wrap items-center gap-3">
                    <Choice label="Health" value={health} options={FILTERS} onChange={setHealthFilter} />
                    <div className="w-64 max-w-full">
                        <Input
                            type="search"
                            aria-label="Filter by application or instance"
                            placeholder="Application or instance"
                            value={text}
                            onChange={event => setSearchText(event.target.value)}
                        />
                    </div>
                </div>
            )}
            <InstanceTable
                query={{data: matches, error: query.error, refetch: query.refetch}}
                hidden={environment === undefined ? [] : ["environment"]}
                empty={query.data?.length === 0
                    ? "No instances. They appear once an application has a target and a release is deployed to it."
                    : "No instances match."}
            />
        </Page>
    );
}
