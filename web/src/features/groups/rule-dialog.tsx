import {useQuery} from "@tanstack/react-query";
import {useMemo, useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {groupQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {describePath} from "@/features/scopes/place-field";
import {Checkbox, Field, Input, Textarea} from "@/ui/field";
import {useSettled} from "@/ui/settled";

import {ChangeDialog, type GroupChange} from "./change-dialog";
import {parseLabels, parseList, writeLabels} from "./group-text";

interface DialogProps {
    readonly node: ScopeNode;
    readonly onClose: () => void;
}

/** Edits the rule that includes instances by what they are, so nobody has to add each new one. */
export function RuleDialog({node, onClose}: DialogProps): ReactElement | null {
    const {id} = useWorkspace();
    const {data, error} = useQuery(groupQuery(id, node.scope.id));

    // The fields start from the present rule, so they wait until it is known.
    return data === undefined && error === null
        ? null
        : <RuleForm node={node} rule={data?.rule} onClose={onClose} />;
}

interface FormProps extends DialogProps {
    readonly rule: Schema<"GroupRule"> | undefined;
}

function RuleForm({node, rule, onClose}: FormProps): ReactElement {
    const {name: root, tree, environments} = useWorkspace();
    const [places, setEnvironmentIds] = useState<ReadonlySet<string>>(new Set(rule?.environmentIds));
    const [applications, setApplicationIds] = useState<ReadonlySet<string>>(new Set(rule?.applicationIds));
    const [providers, setProviderNames] = useState((rule?.providers ?? []).join(", "));
    const [pairs, setLabelText] = useState(writeLabels(rule?.labels));
    const [cleared, setRuleCleared] = useState(false);
    const names: string = useSettled(providers);
    const lines: string = useSettled(pairs);

    const change: GroupChange | undefined = useMemo(() => {
        const labels: Record<string, string> | undefined = parseLabels(lines);
        const listed: string[] = parseList(names);

        if (cleared) {
            return {clearRule: true};
        }

        if (labels === undefined) {
            return undefined;
        }

        const count: number = Object.keys(labels).length;

        if (places.size + applications.size + listed.length + count === 0) {
            return undefined;
        }

        return {
            rule: {
                ...(applications.size === 0 ? {} : {applicationIds: [...applications]}),
                ...(places.size === 0 ? {} : {environmentIds: [...places]}),
                ...(listed.length === 0 ? {} : {providers: listed}),
                ...(count === 0 ? {} : {labels}),
            },
        };
    }, [names, lines, places, applications, cleared]);

    return (
        <ChangeDialog
            title={rule === undefined ? `Include by rule in ${node.scope.name}` : `Rule of ${node.scope.name}`}
            action={cleared ? "Remove rule" : "Save rule"}
            tone={cleared ? "danger" : "primary"}
            outcome={cleared ? "Rule removed" : "Rule saved"}
            groupId={node.scope.id}
            change={names === providers && lines === pairs ? change : undefined}
            onClose={onClose}
        >
            <p className="text-ink-soft">
                Includes every instance that meets all of these conditions, now and later. Their settings stay as they
                are.
            </p>
            {rule !== undefined && <Checkbox label="Remove this rule" checked={cleared} onChange={setRuleCleared} />}
            {!cleared && (
                <>
                    <ChoiceList
                        label="Environments"
                        options={environments}
                        chosen={places}
                        onChange={setEnvironmentIds}
                    />
                    <ChoiceList
                        label="Applications"
                        options={[...tree.nodes.values()]
                            .filter(({scope}) => scope.kind === "application")
                            .map(item => ({id: item.scope.id, name: describePath(item, root)}))}
                        chosen={applications}
                        onChange={setApplicationIds}
                    />
                    <Field
                        label="Labels"
                        hint="One on each line, such as region=eu. These are labels of instances, not of machines."
                        error={parseLabels(pairs) === undefined ? "Write each label as key=value." : undefined}
                    >
                        {links => (
                            <Textarea
                                {...links}
                                code
                                rows={2}
                                value={pairs}
                                onChange={event => setLabelText(event.target.value)}
                            />
                        )}
                    </Field>
                    <Field label="Runs with" hint="Separated by commas, such as docker, pterodactyl.">
                        {links => (
                            <Input
                                {...links}
                                code
                                value={providers}
                                onChange={event => setProviderNames(event.target.value)}
                            />
                        )}
                    </Field>
                </>
            )}
        </ChangeDialog>
    );
}

interface ListProps {
    readonly label: string;
    readonly options: readonly {readonly id: string; readonly name: string}[];
    readonly chosen: ReadonlySet<string>;
    readonly onChange: (chosen: ReadonlySet<string>) => void;
}

/** Longer lists can be searched. */
const FILTER_FLOOR = 8;

function ChoiceList({label, options, chosen, onChange}: ListProps): ReactElement {
    const [text, setFilterText] = useState("");
    const terms: string = text.trim().toLowerCase();

    function toggle(id: string, marked: boolean): void {
        const next = new Set(chosen);

        if (marked) {
            next.add(id);
        } else {
            next.delete(id);
        }

        onChange(next);
    }

    return (
        <fieldset className="min-w-0">
            <legend className="mb-1 font-medium">
                {label}
                <span className="ml-2 font-normal text-ink-mute">
                    {chosen.size === 0 ? "Any" : `${chosen.size} chosen`}
                </span>
            </legend>
            {options.length > FILTER_FLOOR && (
                <Input
                    type="search"
                    aria-label={`Find in ${label.toLowerCase()}`}
                    placeholder="Find"
                    className="mb-1.5"
                    value={text}
                    onChange={event => setFilterText(event.target.value)}
                />
            )}
            <div className="max-h-40 overflow-y-auto">
                {options.filter(({name}) => name.toLowerCase().includes(terms)).map(({id, name}) => (
                    <Checkbox
                        key={id}
                        label={name}
                        checked={chosen.has(id)}
                        onChange={marked => toggle(id, marked)}
                    />
                ))}
            </div>
        </fieldset>
    );
}
