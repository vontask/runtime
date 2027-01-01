import {useState} from "react";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Choice, type ChoiceOption} from "@/ui/field";
import {Callout} from "@/ui/notice";

import {EXPOSURE_PERMISSION, PROTECTION_PERMISSION} from "./conversion-access";
import {
    explainKind,
    locateFinding,
    suggestChoices,
    writeDecisions,
    type Action,
    type Choices,
    type Decisions,
    type Finding,
    type Site,
} from "./credential-findings";

interface DialogProps {
    readonly site: Site;
    readonly findings: readonly Finding[];
    readonly onDecide: (decisions: Decisions) => void;
    readonly onClose: () => void;
}

/** Asks what happens to each credential in content that was about to be saved. */
export function CredentialDialog({site, findings, onDecide, onClose}: DialogProps): ReactElement {
    const {can} = useWorkspace();
    const extracts: boolean = can(PROTECTION_PERMISSION, site);
    const allows: boolean = can(EXPOSURE_PERMISSION, site);
    const [choices, setChoices] = useState<Choices>(() => suggestChoices(findings, extracts));
    const single: boolean = findings.length === 1;
    const kept: number = Object.values(choices).filter(choice => choice === "allow").length;

    function chooseAll(action: Action): void {
        setChoices(Object.fromEntries(findings.map(({id, extractable}) =>
            [id, action === "allow" || extractable ? action : choices[id] ?? ""])));
    }

    return (
        <Dialog
            open
            title={single ? "This looks like a credential" : `${findings.length} values look like credentials`}
            summary={`Nothing has been saved yet. Choose what happens to ${single ? "it" : "each of them"}.`}
            onClose={onClose}
        >
            <Form
                action="Save"
                busy={false}
                blocked={Object.values(choices).includes("")}
                error={null}
                onSubmit={() => onDecide(writeDecisions(choices))}
                onCancel={onClose}
            >
                {!single && (
                    <div className="flex flex-wrap gap-2 empty:hidden">
                        {extracts && findings.some(({extractable}) => extractable)
                            && <Button small onClick={() => chooseAll("extract")}>Store all as secrets</Button>}
                        {allows && <Button small onClick={() => chooseAll("allow")}>Keep all readable</Button>}
                    </div>
                )}
                <ul className="border-t border-edge">
                    {findings.map(finding => (
                        <FindingRow
                            key={finding.id}
                            finding={finding}
                            choice={choices[finding.id] ?? ""}
                            extracts={extracts}
                            allows={allows}
                            onChoose={action => setChoices({...choices, [finding.id]: action})}
                        />
                    ))}
                </ul>
                {kept > 0 && (
                    <Callout tone="warning">
                        Everyone who can read this configuration will see {kept === 1 ? "the value" : "the values"} that
                        you keep. Once published, the history keeps {kept === 1 ? "it" : "them"} permanently.
                    </Callout>
                )}
            </Form>
        </Dialog>
    );
}

interface RowProps {
    readonly finding: Finding;
    readonly choice: Action | "";
    readonly extracts: boolean;
    readonly allows: boolean;
    readonly onChoose: (action: Action) => void;
}

/** Says why an option is missing, or what choosing one does to more than the value. */
function describeLimits({finding, extracts, allows}: RowProps): string | undefined {
    const {extractable, whole, path} = finding;

    if (!extractable) {
        return allows
            ? "This value cannot be replaced by a reference. Remove it from the content, or keep it readable."
            : "This value cannot be replaced by a reference. Remove it from the content, or ask a workspace "
                + "administrator to allow it.";
    }

    if (!extracts && !allows) {
        return "You are not allowed to create secrets here. Refer to an existing secret instead, or ask a workspace "
            + "administrator.";
    }

    return whole && path !== "variable"
        ? "The value cannot be separated from the rest, so the whole file becomes one secret."
        : undefined;
}

function FindingRow(props: RowProps): ReactElement {
    const {finding, choice, extracts, allows, onChoose} = props;
    const {path, kind} = finding;
    const limits: string | undefined = describeLimits(props);
    const place: string = locateFinding(finding);
    const file: string | undefined = path === "variable" || path === "workload" ? undefined : path;

    const options: readonly ChoiceOption<Action | "">[] = [
        ...(finding.extractable && extracts ? [{value: "extract", label: "Store as a secret"} as const] : []),
        ...(allows ? [{value: "allow", label: "Keep readable"} as const] : []),
    ];

    return (
        <li className="grid gap-1.5 border-b border-rule py-3">
            <div>
                <p className="font-mono text-code font-semibold break-all">{place === "" ? file : place}</p>
                <p className="break-words text-ink-soft">
                    {explainKind(kind)}
                    {file !== undefined && place !== "" && `, in ${file}`}
                    {path === "workload" && ", in how the application runs"}
                </p>
            </div>
            {options.length > 0 && (
                <Choice
                    label={`What happens to ${place === "" ? path : place}`}
                    value={choice}
                    options={options}
                    onChange={action => action !== "" && onChoose(action)}
                />
            )}
            {limits !== undefined && <p className="text-note text-ink-mute">{limits}</p>}
        </li>
    );
}
