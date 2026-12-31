import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {Link} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {groupInstancesQuery, groupQuery, provenanceQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {BulkActions} from "@/features/bulk/bulk-dialog";
import {ScopeLink} from "@/features/fleet/scope-link";
import {Button} from "@/ui/button";
import {Dialog} from "@/ui/dialog";
import {Checkbox, Input} from "@/ui/field";
import {Icon} from "@/ui/icon";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Callout, Failure, Pending} from "@/ui/notice";
import {useSettled} from "@/ui/settled";
import {Status} from "@/ui/status";

import {countNoun} from "./group-text";

type Item = Schema<"GroupInstance">;

/** Every instance of a group, whether it lives there or is included, each of them once. */
export function InstanceList({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, slug, findEnvironment, holds} = useWorkspace();
    const {id: scopeId, name} = node.scope;
    const [text, setSearchText] = useState("");
    const [marked, setMarkedIds] = useState<ReadonlySet<string>>(new Set());
    const [asked, setAskedInstance] = useState<Item>();
    const search: string = useSettled(text.trim());
    const instances = useInfiniteQuery(groupInstancesQuery(id, scopeId, search));
    const {data: contents} = useQuery(groupQuery(id, scopeId));
    const controllable: boolean = holds("instance.control");

    function mark(instanceId: string, chosen: boolean): void {
        const next = new Set(marked);

        if (chosen) {
            next.add(instanceId);
        } else {
            next.delete(instanceId);
        }

        setMarkedIds(next);
    }

    if (instances.error !== null) {
        return <Failure error={instances.error} subject={`the instances of ${name}`} retry={instances.refetch} />;
    }

    if (instances.data === undefined) {
        return <Pending />;
    }

    const {pages} = instances.data;
    const items: readonly Item[] = pages.flatMap(page => page.items);
    const picked: boolean = marked.size > 0;

    return (
        <>
            <div className="mb-3 flex flex-wrap items-center gap-2">
                <div className="w-64 max-w-full">
                    <Input
                        type="search"
                        aria-label="Find an instance by name"
                        placeholder="Instance"
                        value={text}
                        onChange={event => setSearchText(event.target.value)}
                    />
                </div>
                {controllable && items.length > 0 && (
                    <>
                        <span role="status" className="ml-1 text-ink-soft">
                            {picked
                                ? `${countNoun(marked.size, "instance")} chosen`
                                : search === "" ? `All ${contents?.instances ?? ""}` : `Every match for “${search}”`}
                        </span>
                        <BulkActions
                            selection={picked
                                ? {instanceIds: [...marked]}
                                : {scopeIds: [scopeId], ...(search === "" ? {} : {filter: {search}})}}
                            onDone={() => setMarkedIds(new Set())}
                        />
                        {picked && (
                            <Button small tone="quiet" onClick={() => setMarkedIds(new Set())}>Clear</Button>
                        )}
                    </>
                )}
            </div>
            {pages[0]?.incomplete === true && (
                <div className="mb-3">
                    <Callout>{name} also holds instances that you cannot see. They are not listed or counted.</Callout>
                </div>
            )}
            {items.length === 0
                ? <p className="py-3 text-ink-mute">{search === "" ? "No instances yet." : "No instances match."}</p>
                : (
                    <Ledger
                        label={`Instances of ${name}`}
                        columns={["Instance", "Application", "Environment", "Belongs here because", ""]}
                    >
                        {items.map(item => (
                            <tr key={item.instanceId}>
                                <Cell>
                                    <span className="flex items-start">
                                        {controllable && (
                                            <Checkbox
                                                label={<span className="sr-only">{item.name}</span>}
                                                checked={marked.has(item.instanceId)}
                                                onChange={chosen => mark(item.instanceId, chosen)}
                                            />
                                        )}
                                        <Link
                                            to="/$workspace/instances/$instanceId"
                                            params={{workspace: slug, instanceId: item.instanceId}}
                                            search={previous => ({env: previous.env})}
                                            className="mt-0.5 font-mono text-code font-semibold decoration-edge underline-offset-3 hover:underline"
                                        >
                                            {item.name}
                                        </Link>
                                    </span>
                                </Cell>
                                <Cell label="Application">
                                    <ScopeLink scopeId={item.applicationId} environmentId={item.environmentId} />
                                </Cell>
                                <Cell label="Environment">{findEnvironment(item.environmentId)?.name}</Cell>
                                <Cell label="Belongs here because">
                                    <span className="inline-flex flex-wrap items-center gap-x-3">
                                        {item.relation === "home"
                                            ? "It lives here"
                                            : (
                                                <span className="inline-flex items-center gap-1.5">
                                                    <Icon name="link" size={14} className="text-ink-mute" />
                                                    It is included
                                                </span>
                                            )}
                                        {item.waiting && <Status tone="waiting">Waits for approval</Status>}
                                    </span>
                                </Cell>
                                <Cell>
                                    <Button
                                        small
                                        tone="quiet"
                                        aria-label={`Explain why ${item.name} is here`}
                                        onClick={() => setAskedInstance(item)}
                                    >
                                        Explain
                                    </Button>
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                )}
            <More query={instances} label="Load more" />
            {asked !== undefined && (
                <ReasonDialog node={node} item={asked} onClose={() => setAskedInstance(undefined)} />
            )}
        </>
    );
}

interface ReasonProps {
    readonly node: ScopeNode;
    readonly item: Item;
    readonly onClose: () => void;
}

function explainReason({scope, home, included, matched}: Schema<"GroupReason">): string {
    const parts: readonly string[] = [
        home ? "is its application" : "",
        included ? `includes ${scope.kind === "application" ? "it" : "it or its application"}` : "",
        matched ? "has a rule that matches it" : "",
    ].filter(part => part !== "");

    return `${scope.name} ${new Intl.ListFormat("en-AU").format(parts)}`;
}

function ReasonDialog({node, item, onClose}: ReasonProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(provenanceQuery(id, node.scope.id, item.instanceId));

    return (
        <Dialog open title={`Why ${item.name} is in ${node.scope.name}`} onClose={onClose}>
            <div className="grid gap-4 overflow-y-auto px-5 pt-1 pb-5">
                {error !== null && <Failure error={error} subject="the reason" retry={refetch} />}
                {error === null && data === undefined && <Pending rows={2} />}
                {data !== undefined && (
                    <>
                        <div>
                            <h3 className="font-medium">Shortest way</h3>
                            <ol className="mt-1 flex flex-wrap items-center gap-1.5">
                                {data.path.map(scope => (
                                    <li key={scope.id} className="flex items-center gap-1.5">
                                        {scope.name}
                                        <Icon name="right" size={12} className="text-ink-mute" />
                                    </li>
                                ))}
                                <li className="font-mono text-code font-semibold">{item.name}</li>
                            </ol>
                        </div>
                        <div>
                            <h3 className="font-medium">Everything that brings it here</h3>
                            <ul className="mt-1 border-t border-rule">
                                {data.reasons.map(reason => (
                                    <li key={reason.scope.id} className="border-b border-rule py-1.5">
                                        {explainReason(reason)}
                                    </li>
                                ))}
                            </ul>
                        </div>
                        {data.incomplete && (
                            <p className="text-ink-mute">Part of the way is hidden from you.</p>
                        )}
                    </>
                )}
            </div>
        </Dialog>
    );
}
