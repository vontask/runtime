import {useQueries, useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {isCode} from "@/api/client";
import {contentQuery, liveChangeQuery, siblingsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import type {Operation} from "@/features/configuration/patch-path";
import {countNoun} from "@/features/groups/group-text";
import {Button} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Cell, Ledger} from "@/ui/ledger";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";

import {KeyName, ValueMark} from "./change-content";
import {findFormer, findValue, joinKey, readOperations, type KeyValue} from "./change-keys";
import {DecisionDialog} from "./decision-dialog";
import {groupChanges, listActions, nameInstances, type ChangeGroup, type LoopAction} from "./loop-actions";
import type {LiveChange} from "./loop-text";

interface SectionProps {
    readonly change: LiveChange;
}

/** Shows both sides of a conflict. They are instances of the application, or an instance and the configuration. */
export function ConflictSection({change}: SectionProps): ReactElement {
    return change.reason === "instances_diverge"
        ? <InstanceConflict change={change} />
        : <SourceConflict change={change} />;
}

function SourceConflict({change}: SectionProps): ReactElement {
    const {id} = useWorkspace();
    const {applicationId, environmentId, path, detail} = change;
    const operations: readonly Operation[] = readOperations(detail?.patch);
    const present = useQuery(contentQuery(id, {kind: "effective", scopeId: applicationId, environmentId, path}));

    return (
        <Section
            title="Both sides changed the same place"
            note={"The configuration was edited after this instance received its release, and so was the running file. "
                + "Publish the change to use the values of the machine, or restore the file to keep the "
                + "configured ones."}
        >
            <Ledger label="Conflicting keys" columns={["Key", "Released", "On the machine"]}>
                {detail?.conflicts.map(({path: key}) => (
                    <tr key={key}>
                        <Cell><KeyName name={key} /></Cell>
                        <Cell label="Released"><ValueMark value={findFormer(operations, key)} /></Cell>
                        <Cell label="On the machine"><ValueMark strong value={findValue(operations, key)} /></Cell>
                    </tr>
                ))}
            </Ledger>
            <h3 className="mt-5 mb-1.5 font-semibold">What the configuration changed since the release</h3>
            {present.error !== null && (isCode(present.error, "not_found")
                ? <p className="text-ink-soft">The configuration no longer contains this file.</p>
                : <Failure error={present.error} subject="the present configuration" retry={present.refetch} />)}
            {present.isPending && <Pending rows={3} />}
            {present.data?.text !== undefined && (
                <CodeView
                    label={`Published changes to ${path}`}
                    path={path}
                    value={present.data.text}
                    original={detail?.before ?? ""}
                />
            )}
        </Section>
    );
}

/** More versions than this are not compared side by side, and can be opened one by one. */
const SIDE_LIMIT = 5;

interface Choice {
    readonly group: ChangeGroup;
    readonly action: LoopAction;
}

function nameColumn(key: string): string {
    return key === "" ? "Whole file" : key;
}

function InstanceConflict({change}: SectionProps): ReactElement {
    const {id, can} = useWorkspace();
    const {data, error, refetch} = useQuery(siblingsQuery(id, change));
    const [choice, setChosenSide] = useState<Choice>();
    const groups: readonly ChangeGroup[] = groupChanges(data ?? []);
    const sides: readonly ChangeGroup[] = groups.slice(0, SIDE_LIMIT);
    const details = useQueries({queries: sides.map(side => liveChangeQuery(id, side.change.id))});

    const versions = sides.map((side, index) => ({
        side,
        operations: readOperations(details[index]?.data?.detail?.patch),
    }));

    const keys: readonly string[] = [...new Set(versions.flatMap(version => version.operations.map(joinKey)))];

    return (
        <Section
            title="Instances disagree"
            note="Choose the version that the application should have. The next deployment gives it to every instance."
        >
            {error !== null && <Failure error={error} subject="the other versions" retry={refetch} />}
            {data === undefined && error === null && <Pending rows={3} />}
            {sides.length > 0 && (
                <Ledger label="Versions of the file" columns={["Version", ...keys.map(nameColumn), ""]}>
                    {versions.map(({side, operations}) => {
                        const names: string = nameInstances(side);

                        const action: LoopAction | undefined = listActions(side.change, can)
                            .find(key => key === "publish" || key === "propose");

                        return (
                            <tr key={side.change.id}>
                                <Cell>
                                    <span className="font-medium">{names}</span>
                                    {side.change.id === change.id && (
                                        <span className="block text-note text-ink-mute">The change on this page</span>
                                    )}
                                </Cell>
                                {keys.map(key => (
                                    <Cell key={key} label={nameColumn(key)}>
                                        <VersionValue value={findValue(operations, key)} />
                                    </Cell>
                                ))}
                                <Cell>
                                    {action !== undefined && (
                                        <Button
                                            small
                                            aria-label={`Use this version, from ${names}`}
                                            onClick={() => setChosenSide({group: side, action})}
                                        >
                                            Use this version
                                        </Button>
                                    )}
                                </Cell>
                            </tr>
                        );
                    })}
                </Ledger>
            )}
            {groups.length > SIDE_LIMIT && (
                <p className="mt-2 text-ink-soft">
                    The list of other instances below leads to {countNoun(groups.length - SIDE_LIMIT, "more version")}.
                </p>
            )}
            {choice !== undefined && (
                <DecisionDialog
                    changes={[choice.group.change, ...choice.group.peers]}
                    action={choice.action}
                    onClose={() => setChosenSide(undefined)}
                />
            )}
        </Section>
    );
}

/** A version that does not mention a key left it as it was released. */
function VersionValue({value}: {readonly value: KeyValue}): ReactElement {
    return value.kind === "unknown"
        ? <span className="text-ink-mute">As released</span>
        : <ValueMark strong value={value} />;
}
