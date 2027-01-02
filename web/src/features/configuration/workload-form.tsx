import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import {useWorkspace} from "@/app/workspace";
import {CodeView} from "@/ui/code";
import {Choice} from "@/ui/field";
import {Failure, Pending} from "@/ui/notice";

import {useKept, useUnsaved} from "@/features/files/file-keep";

import {createKey} from "./layers";
import {EditorArea, SaveBar, type EditorBody} from "./save-bar";
import {CrashSection} from "./workload-crash";
import {readDrafts, writeDrafts, type WorkloadDrafts} from "./workload-drafts";
import {useInheritance} from "./workload-inheritance";
import {isFields, resolveWorkload, type Contribution, type Fields} from "./workload-layers";
import {LimitsSection} from "./workload-limits";
import {PanelSection} from "./workload-panel";
import {ProcedureSection} from "./workload-procedure";
import {StopSection} from "./workload-stop";
import {VolumesSection} from "./workload-volumes";

/** Valid keys with neutral values, so a first workload does not start from an empty page. */
const STARTER: Fields = {
    image: "",
    command: [],
    mount: "/data",
    resources: {memoryBytes: 536870912},
    readiness: {kind: "running"},
};

const FIELDS: readonly string[] = [
    "image", "command", "user", "environment", "ports", "mount", "resources", "readiness", "stopSeconds", "live",
    "hooks", "rollout", "limits", "volumes", "crash", "install", "upgrade", "stop", "settings", "panelVariables",
    "template",
];

function parseObject(text: string): Fields | string {
    try {
        const value: unknown = JSON.parse(text);

        return isFields(value) ? value : "The workload must be a JSON object.";
    } catch (exception) {
        return exception instanceof Error ? exception.message : "This is not valid JSON.";
    }
}

/** Waits for the layers above, because what they set decides what this layer can leave out. */
export function WorkloadForm({body}: {readonly body: EditorBody}): ReactElement {
    const {environment: viewed, findEnvironment} = useWorkspace();
    const {node, environmentId} = body;
    const {contributions, error, retry} = useInheritance(node, findEnvironment(environmentId) ?? viewed);

    if (error !== null) {
        return <Failure error={error} subject="what this layer inherits" retry={retry} />;
    }

    if (contributions === undefined) {
        return <Pending rows={6} label="Loading workload" />;
    }

    const own: string = createKey(node.scope.id, environmentId);
    const general: string = createKey(node.scope.id, undefined);

    // Everything after the edited layer is more specific. The scope's own general layer lies below its environments.
    const below: readonly Contribution[] = contributions.filter(({key}) => key !== own
        && (!key.startsWith(general) || (environmentId !== undefined && key === general)));

    return <LayerForm body={body} inherited={below} />;
}

type FormView = "settings" | "document";

/** Says why nothing can be added to the draft. A mistake in the JSON is explained below the text. */
function explainBlock(result: Fields | undefined, view: FormView): string | undefined {
    if (result !== undefined) {
        return "Nothing is changed yet.";
    }

    return view === "settings" ? "Correct or complete the values above first." : undefined;
}

interface LayerProps {
    readonly body: EditorBody;
    readonly inherited: readonly Contribution[];
}

function LayerForm({body, inherited}: LayerProps): ReactElement {
    const {node, owner, held, onSave} = body;
    const stored: Fields | undefined = held?.change?.workload ?? held?.entry?.workload;
    const base: Fields = resolveWorkload(inherited);
    const first: boolean = stored === undefined && inherited.length === 0;
    const origin: Fields = stored ?? (first ? STARTER : {});
    const [layer, setLayerFields] = useKept<Fields>(owner, "fields", () => origin);
    const [drafts, setFormDrafts] = useKept<WorkloadDrafts>(owner, "drafts", () => readDrafts(layer, base));
    const [view, setFormView] = useKept<FormView>(owner, "view", () => first ? "document" : "settings");
    const [text, setJsonText] = useKept(owner, "document", () => JSON.stringify(layer, null, 2));
    const [initial, setInitialText] = useState(text);

    /** The form writes some values in another way than they were stored, which is not a change. */
    const [untouched] = useState(() => JSON.stringify(writeDrafts(origin, readDrafts(origin, base), base).layer));
    const [refused, setSwitchRefused] = useState(false);

    const written = writeDrafts(layer, drafts, base);
    const parsed: Fields | string = parseObject(text);
    const document: Fields | undefined = typeof parsed === "string" ? undefined : parsed;
    const settings: Fields | undefined = written.valid ? written.layer : undefined;
    const result: Fields | undefined = view === "document" ? document : settings;
    const vacant: boolean = stored === undefined && result !== undefined && Object.keys(result).length === 0;

    // Text that cannot be read was written by somebody, because everything that is stored can be.
    const content: string | undefined = result === undefined ? undefined : JSON.stringify(result);

    useUnsaved(owner, content !== JSON.stringify(origin) && content !== untouched);

    function switchView(next: FormView): void {
        // Leaving a view with a mistake in it would lose what was typed there.
        setSwitchRefused(result === undefined);

        if (result === undefined) {
            return;
        }

        const content: string = JSON.stringify(result, null, 2);

        setLayerFields(result);
        setFormDrafts(readDrafts(result, base));
        setInitialText(content);
        setJsonText(content);
        setFormView(next);
    }

    function updatePart<Name extends keyof WorkloadDrafts>(name: Name, draft: WorkloadDrafts[Name]): void {
        setFormDrafts(current => ({...current, [name]: draft}));
    }

    const bar: ReactElement = (
        <SaveBar
            body={body}
            blocked={result === undefined || vacant}
            reason={explainBlock(result, view)}
            onSave={() => result !== undefined && onSave({workload: result})}
        />
    );

    return (
        <EditorArea bar={bar}>
            <Choice
                label="Edit as"
                value={view}
                options={[{value: "settings", label: "Settings"}, {value: "document", label: "JSON"}]}
                onChange={switchView}
            />
            <p role="status" className="mt-1.5 text-note text-fail empty:hidden">
                {refused && result === undefined && "Correct the mistakes here before changing the view."}
            </p>
            {view === "settings" && (
                <>
                    <FormSection
                        title="Limits"
                        note="Enforced while the application runs. Placement uses reservations instead."
                    >
                        <LimitsSection
                            draft={drafts.limits}
                            problems={written.problems.limits}
                            inherited={inherited}
                            onChange={draft => updatePart("limits", draft)}
                        />
                    </FormSection>
                    <FormSection
                        title="Volumes"
                        note="Directories of one instance. No release changes them, and they outlive the instance."
                    >
                        <VolumesSection
                            draft={drafts.volumes}
                            problems={written.problems.volumes}
                            inherited={inherited}
                            onChange={draft => updatePart("volumes", draft)}
                        />
                    </FormSection>
                    <FormSection title="After a crash" note="What happens when the application exits by itself.">
                        <CrashSection
                            draft={drafts.crash}
                            problems={written.problems.crash}
                            inherited={inherited}
                            onChange={draft => updatePart("crash", draft)}
                        />
                    </FormSection>
                    <FormSection title="Stopping" note="How the application is asked to stop, and how long it has.">
                        <StopSection
                            draft={drafts.stop}
                            wait={drafts.stopSeconds}
                            problems={{...written.problems.stop, ...written.problems.stopSeconds}}
                            inherited={inherited}
                            onChange={draft => updatePart("stop", draft)}
                            onWait={wait => updatePart("stopSeconds", wait)}
                        />
                    </FormSection>
                    <FormSection
                        title="Panel compatibility"
                        note="For applications and images made for Pterodactyl or Pelican."
                    >
                        <PanelSection
                            draft={drafts.panelVariables}
                            inherited={inherited}
                            onChange={draft => updatePart("panelVariables", draft)}
                        />
                    </FormSection>
                    <FormSection
                        title="Installation"
                        note="Produces the application's own files, such as a server's JAR, in a separate container."
                    >
                        <ProcedureSection
                            name="install"
                            draft={drafts.install}
                            problems={written.problems.install}
                            inherited={inherited}
                            onChange={draft => updatePart("install", draft)}
                        />
                    </FormSection>
                    <FormSection
                        title="Upgrade"
                        note="Changes live data for a new release, such as the schema of a database."
                    >
                        <ProcedureSection
                            name="upgrade"
                            draft={drafts.upgrade}
                            problems={written.problems.upgrade}
                            inherited={inherited}
                            onChange={draft => updatePart("upgrade", draft)}
                        />
                    </FormSection>
                    <p className="mt-8 max-w-2xl text-note text-ink-mute">
                        The image, command, ports, readiness, and everything else about the workload can be edited as
                        JSON. So can the remaining limits of a procedure, such as processes and swap.
                    </p>
                </>
            )}
            {view === "document" && (
                <>
                    <p className="mt-4 mb-2 max-w-2xl text-ink-soft">
                        {inherited.length > 0
                            && "Write only what this layer changes. A null removes an inherited value."}
                        {inherited.length === 0 && `Describes how ${node.scope.kind === "application"
                            ? "this application runs"
                            : "applications here run"}.`}
                        {" Known fields are "}
                        {FIELDS.map((field, index) => (
                            <span key={field}>
                                {index === FIELDS.length - 1 && "and "}
                                <code className="font-mono text-code">{field}</code>
                                {index === FIELDS.length - 1 ? "." : ", "}
                            </span>
                        ))}
                    </p>
                    <CodeView label="Edit workload" path="workload.json" value={initial} onChange={setJsonText} />
                    <p role="status" className="mt-1.5 min-h-5 text-note text-fail">
                        {typeof parsed === "string" ? parsed : undefined}
                    </p>
                </>
            )}
        </EditorArea>
    );
}

interface SectionProps {
    readonly title: string;
    readonly note: string;
    readonly children: ReactNode;
}

function FormSection({title, note, children}: SectionProps): ReactElement {
    return (
        <section aria-label={title} className="mt-6 max-w-3xl border-t border-edge pt-4">
            <h3 className="font-semibold">{title}</h3>
            <p className="mb-4 text-ink-mute">{note}</p>
            {children}
        </section>
    );
}
