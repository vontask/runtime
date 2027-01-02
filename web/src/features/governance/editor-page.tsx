import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams, useSearch} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Permission, Place} from "@/api/access";
import {api, unwrap, type Schema} from "@/api/client";
import {effectivePolicyQuery, instancesQuery, policiesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {PlaceField, type PlaceValue} from "@/features/scopes/place-field";
import {Button, buttonClass} from "@/ui/button";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {DetectionForm} from "./detection-form";
import {checkDetection, exemptsValues, readDetection, writeDetection} from "./detection-settings";
import {LoopForm} from "./loop-form";
import {checkDraft, publishesAlone, readSettings, writeSettings, type Problems} from "./loop-settings";
import {isPattern} from "./path-pattern";
import {PolicyPlace} from "./policy-place";
import {POLICY_KINDS} from "./policy-text";
import {needsApproval, ProposeDialog} from "./propose-dialog";

/** The kinds whose settings need a page of their own. */
export type EditorKind = "loop" | "detection";

type Policy = Schema<"Policy">;

/** Such a policy asks for no approval, but the settings of every kind state it. */
const NO_APPROVAL = {approvals: 0, separateAuthors: false, separatePublisher: false} as const;

export function EditorPage(): ReactElement {
    const {id, can, holds} = useWorkspace();
    const {policyId = "new"} = useParams({strict: false});
    const {show} = useSearch({strict: false});
    const {data, error, refetch} = useQuery(policiesQuery(id));
    const fresh: boolean = policyId === "new";
    const policy: Policy | undefined = data?.find(item => item.id === policyId);

    if (fresh) {
        return holds("policy.manage")
            ? <PolicyEditor key={show} kind={show === "detection" ? "detection" : "loop"} policy={undefined} />
            : <RefusalPage text="Adding a policy needs permission to manage policies." />;
    }

    if (error !== null) {
        return <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this policy" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending rows={6} /></div>;
    }

    if (policy === undefined) {
        return <RefusalPage text="This policy has been deleted, or you cannot see it." />;
    }

    if (!can("policy.manage", {scopeId: policy.scopeId, environmentId: policy.environmentId})) {
        return <RefusalPage text="Changing this policy needs permission to manage policies where it applies." />;
    }

    if (policy.kind !== "loop" && policy.kind !== "detection") {
        return <RefusalPage text="This policy asks for approval. Edit it in the list of policies." />;
    }

    return <PolicyEditor key={policy.id} kind={policy.kind} policy={policy} />;
}

function PolicyTrail(): ReactElement {
    const {slug} = useWorkspace();

    return (
        <Link
            to="/$workspace/settings/$section"
            params={{workspace: slug, section: "policies"}}
            search={previous => ({env: previous.env})}
            className="hover:text-ink hover:underline"
        >
            Policies
        </Link>
    );
}

function RefusalPage({text}: {readonly text: string}): ReactElement {
    return <Page title="Policy" crumbs={[<PolicyTrail key="policies" />]}><p className="text-ink-soft">{text}</p></Page>;
}

interface EditorProps {
    readonly kind: EditorKind;
    readonly policy: Policy | undefined;
}

interface Demand {
    readonly permission: Permission;
    readonly needed: boolean;
    readonly text: string;
}

function PolicyEditor({kind, policy}: EditorProps): ReactElement {
    const {id, slug, environment, can} = useWorkspace();
    const {scope, item} = useSearch({strict: false});
    const [mandatory, setPolicyMandatory] = useState(policy?.settings.mandatory ?? false);
    const [loop, setLoopDraft] = useState(() => readSettings(policy?.settings.loop));
    const [detection, setDetectionDraft] = useState(() => readDetection(policy?.settings.detection));
    const [attempted, setSaveAttempted] = useState(false);
    const [instanceId, setTargetInstance] = useState(policy?.instanceId ?? item);
    const [pattern, setPathPattern] = useState(policy?.path ?? "");

    const [place, setPolicyPlace] = useState<PlaceValue>(() => ({
        scopeId: policy?.scopeId ?? scope ?? "",
        environmentId: policy === undefined ? environment?.id : policy.environmentId,
    }));

    const {scopeId, environmentId} = place;
    const path: string | undefined = pattern.trim() === "" ? undefined : pattern.trim();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();
    const located: Place = {scopeId, environmentId};

    const effective = useQuery({
        ...effectivePolicyQuery(id, {kind, ...place, instanceId}),
        enabled: scopeId !== "" && kind === "loop",
    });

    const problems: Problems = {
        ...(kind === "loop" ? checkDraft(loop, {environmentId, path}) : checkDetection(detection)),
        ...(scopeId === "" ? {scope: "Choose where the policy applies."} : {}),
        ...(path !== undefined && !isPattern(path) ? {path: "Enter a pattern without a leading slash."} : {}),
    };

    const written: Schema<"PolicySettings"> = {
        ...NO_APPROVAL,
        mandatory,
        ...(kind === "loop" ? {loop: writeSettings(loop)} : {detection: writeDetection(detection)}),
    };

    const demands: readonly Demand[] = [
        {
            permission: "config.publish",
            needed: written.loop !== undefined && publishesAlone(written.loop),
            text: "Publishing automatically requires permission to publish there.",
        },
        {
            permission: "secret.write",
            needed: written.loop?.credentials === "adopt",
            text: "Adopting credentials needs your permission to change secrets there.",
        },
        {
            permission: "secret.declassify",
            needed: kind === "detection" && exemptsValues(detection),
            text: "An exception needs your permission to declassify secrets there.",
        },
    ];

    const lacking: readonly Demand[] = scopeId === ""
        ? []
        : demands.filter(({permission, needed}) => needed && !can(permission, located));

    const created: Schema<"PolicyCreate"> = {
        kind,
        scopeId,
        ...(environmentId === undefined ? {} : {environmentId}),
        ...(instanceId === undefined ? {} : {instanceId}),
        ...(path === undefined ? {} : {path}),
        settings: written,
    };

    const mutation = useMutation({
        mutationFn: () => policy === undefined
            ? unwrap(api.POST("/workspaces/{workspaceId}/policies", {
                params: {path: {workspaceId: id}},
                body: created,
            }))
            : unwrap(api.PUT("/workspaces/{workspaceId}/policies/{policyId}", {
                params: {path: {workspaceId: id, policyId: policy.id}},
                body: {version: policy.version, settings: written},
            })),
        onSuccess: () => {
            announce(policy === undefined ? "Policy added" : "Policy saved");

            void navigate({
                to: "/$workspace/scopes/$scopeId/$view",
                params: {workspace: slug, scopeId, view: "policies"},
                search: previous => ({env: previous.env}),
            });
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "policy"]}),
    });

    const label: string = kind === "loop" ? "Loop" : POLICY_KINDS[kind].label.toLowerCase();
    const invalid: boolean = Object.keys(problems).length > 0;
    const shown: Problems = attempted ? problems : {};

    return (
        <Page
            title={policy === undefined ? `Add ${label} policy` : `Edit ${label} policy`}
            crumbs={[<PolicyTrail key="policies" />]}
            summary={kind === "loop"
                ? "Decides what happens when files on running instances differ from what was published."
                : "Says what counts as a credential, where the built-in detection misses one or is wrong."}
        >
            <form
                noValidate
                className="max-w-4xl"
                onSubmit={event => {
                    event.preventDefault();
                    setSaveAttempted(true);

                    if (!invalid && lacking.length === 0 && !mutation.isPending) {
                        mutation.mutate();
                    }
                }}
            >
                <Section title="Where it applies">
                    {policy !== undefined && <p className="py-1"><PolicyPlace policy={policy} /></p>}
                    {policy === undefined && (
                        <div className="mt-3 grid gap-4">
                            <PlaceField
                                value={place}
                                permission="policy.manage"
                                hint="Covers everything below it. The closest policy decides."
                                onChange={value => {
                                    setPolicyPlace(value);
                                    setTargetInstance(undefined);
                                }}
                            />
                            {shown["scope"] !== undefined && <p className="text-fail">{shown["scope"]}</p>}
                            {kind === "loop" && (
                                <div className="grid gap-4 sm:grid-cols-2">
                                    <InstanceField place={place} value={instanceId} onChange={setTargetInstance} />
                                    <Field
                                        label="Path (optional)"
                                        hint={(
                                            <>
                                                Limits it to matching files, such as{" "}
                                                <code className="font-mono">config/**</code>. A single{" "}
                                                <code className="font-mono">*</code> stays within one folder.
                                            </>
                                        )}
                                        error={shown["path"]}
                                    >
                                        {links => (
                                            <Input
                                                {...links}
                                                code
                                                value={pattern}
                                                onChange={event => setPathPattern(event.target.value)}
                                            />
                                        )}
                                    </Field>
                                </div>
                            )}
                        </div>
                    )}
                </Section>
                {kind === "loop" && (
                    <LoopForm
                        draft={loop}
                        problems={shown}
                        place={{environmentId, path}}
                        sources={effective.data?.sources ?? []}
                        ownId={policy?.id}
                        onChange={change => setLoopDraft({...loop, ...change})}
                    />
                )}
                {kind === "detection" && (
                    <DetectionForm
                        draft={detection}
                        problems={shown}
                        onChange={change => setDetectionDraft({...detection, ...change})}
                    />
                )}
                <Section title="Policies below">
                    <div className="mt-3">
                        <Checkbox
                            label="Mandatory for everything below"
                            note={kind === "loop"
                                ? "Closer policies can only repeat how changes and files are handled. They can be "
                                    + "stricter about connections and compliance."
                                : "No closer policy can turn one of its credentials into an ordinary value."}
                            checked={mandatory}
                            onChange={setPolicyMandatory}
                        />
                    </div>
                </Section>
                <div className="mt-9 grid gap-3 border-t border-rule pt-5">
                    {lacking.map(({permission, text}) => <Callout key={permission} tone="warning">{text}</Callout>)}
                    {attempted && invalid && (
                        <p role="alert" className="text-fail">Correct the marked settings before you save the policy.</p>
                    )}
                    {!needsApproval(mutation.error) && <Refusal error={mutation.error} />}
                    <div className="flex gap-2">
                        <Button type="submit" tone="primary" busy={mutation.isPending} disabled={lacking.length > 0}>
                            {policy === undefined ? "Add policy" : "Save policy"}
                        </Button>
                        <Link
                            to="/$workspace/settings/$section"
                            params={{workspace: slug, section: "policies"}}
                            search={previous => ({env: previous.env})}
                            className={buttonClass("quiet")}
                        >
                            Cancel
                        </Link>
                    </div>
                </div>
            </form>
            {needsApproval(mutation.error) && (
                <ProposeDialog
                    refusal={mutation.error}
                    subject={{
                        kind: "change",
                        change: policy === undefined
                            ? {action: "policy.create", policy: created}
                            : {
                                action: "policy.update",
                                resourceId: policy.id,
                                update: {version: policy.version, settings: written},
                            },
                    }}
                    onClose={mutation.reset}
                />
            )}
        </Page>
    );
}

interface InstanceProps {
    readonly place: PlaceValue;
    readonly value: string | undefined;
    readonly onChange: (instanceId: string | undefined) => void;
}

/** Offers the instances of an application, because no other scope has any of its own. */
function InstanceField({place: {scopeId, environmentId}, value, onChange}: InstanceProps): ReactElement {
    const {id, findScope, holds} = useWorkspace();
    const possible: boolean = findScope(scopeId)?.scope.kind === "application" && holds("instance.read");

    const {data = []} = useQuery({
        ...instancesQuery(id, {applicationId: scopeId, ...(environmentId === undefined ? {} : {environmentId})}),
        enabled: possible,
    });

    return (
        <Field
            label="Instance"
            hint={possible
                ? "One instance can have a policy of its own."
                : "Choose an application to limit it to one instance."}
        >
            {links => (
                <Select
                    {...links}
                    disabled={!possible}
                    value={value ?? ""}
                    onChange={event => onChange(event.target.value || undefined)}
                >
                    <option value="">All instances</option>
                    {data.map(instance => <option key={instance.id} value={instance.id}>{instance.name}</option>)}
                </Select>
            )}
        </Field>
    );
}
