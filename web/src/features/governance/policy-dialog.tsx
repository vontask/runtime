import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {membersQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {PlaceField, type PlaceValue} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Choice, Field, Input, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";
import {useToast} from "@/ui/toast";

import {PolicyPlace} from "./policy-place";
import {APPROVAL_KINDS, POLICY_KINDS} from "./policy-text";
import {needsApproval, ProposeDialog} from "./propose-dialog";

type Kind = Schema<"PolicyKind">;

/** Which files of an instance a protected policy covers. */
type Reach = "everywhere" | "live" | "volume";

interface DialogProps {
    /** Undefined creates one. */
    readonly policy: Schema<"Policy"> | undefined;
    /** Where a new policy starts out. */
    /** The kind that a new policy starts with. */
    readonly type?: Kind;
    readonly initial?: PlaceValue;
    readonly onClose: () => void;
}

const APPROVAL_LIMIT = 20;

const KINDS: readonly Kind[] = [...APPROVAL_KINDS, "protected"];

const NEW_SETTINGS: Schema<"PolicySettings"> = {
    mandatory: false,
    approvals: 1,
    separateAuthors: true,
    separatePublisher: false,
};

export function PolicyDialog({policy, type = "publication", initial, onClose}: DialogProps): ReactElement {
    const {id, tree, can} = useWorkspace();
    const [kind, setPolicyKind] = useState<Kind>(policy?.kind ?? type);
    const [pattern, setPathPattern] = useState("");
    const [reach, setReach] = useState<Reach>("everywhere");
    const [volume, setVolume] = useState("");
    const [note, setNote] = useState("");
    const [settings, setPolicySettings] = useState(policy?.settings ?? NEW_SETTINGS);
    const [approvals, setApprovalCount] = useState(String(settings.approvals));
    const [named, setReviewersNamed] = useState(settings.reviewers !== undefined);

    const [place, setPolicyPlace] = useState<PlaceValue>(initial ?? {
        scopeId: can("policy.manage") ? tree.root?.scope.id ?? "" : "",
        environmentId: undefined,
    });

    const client = useQueryClient();
    const announce = useToast();
    const quantity: number = /^\d+$/.test(approvals) ? Number.parseInt(approvals, 10) : Number.NaN;
    const valid: boolean = quantity >= 0 && quantity <= APPROVAL_LIMIT;
    const reviewers: string[] = named ? settings.reviewers ?? [] : [];
    const restricted = kind === "protected";
    const path: string = kind === "publication" || restricted ? pattern.trim() : "";

    const written: Schema<"PolicySettings"> = restricted ? {
        mandatory: true,
        approvals: 0,
        separateAuthors: false,
        separatePublisher: false,
    } : {
        mandatory: settings.mandatory,
        approvals: quantity,
        separateAuthors: settings.separateAuthors,
        separatePublisher: settings.separatePublisher,
        ...(reviewers.length > 0 ? {reviewers} : {}),
    };

    const created: Schema<"PolicyCreate"> = {
        kind,
        scopeId: place.scopeId,
        ...(place.environmentId === undefined ? {} : {environmentId: place.environmentId}),
        ...(path === "" ? {} : {path}),
        ...(restricted && reach !== "everywhere" ? {volume: reach === "live" ? "" : volume.trim()} : {}),
        ...(restricted && note.trim() !== "" ? {note: note.trim()} : {}),
        settings: written,
    };

    const incomplete: boolean = restricted
        ? path === "" || (reach === "volume" && volume.trim() === "")
        : !valid || (named && reviewers.length === 0 && quantity > 0);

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

            onClose();
        },
        onSettled: () => client.invalidateQueries({queryKey: [id, "policy"]}),
    });

    if (needsApproval(mutation.error)) {
        const change: Schema<"ProposalChange"> = policy === undefined
            ? {action: "policy.create", policy: created}
            : {action: "policy.update", resourceId: policy.id, update: {version: policy.version, settings: written}};

        return <ProposeDialog subject={{kind: "change", change}} refusal={mutation.error} onClose={onClose} />;
    }

    return (
        <Dialog
            open
            title={policy === undefined ? "Add policy" : `Edit ${POLICY_KINDS[policy.kind].label.toLowerCase()} policy`}
            summary={policy !== undefined && <PolicyPlace policy={policy} />}
            onClose={onClose}
        >
            <Form
                action={policy === undefined ? "Add policy" : "Save policy"}
                busy={mutation.isPending}
                blocked={place.scopeId === "" || incomplete}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {policy === undefined && (
                    <>
                        <Field label="Policy type" hint={`Applies before ${POLICY_KINDS[kind].detail}.`}>
                            {links => (
                                <Select
                                    {...links}
                                    value={kind}
                                    onChange={event => setPolicyKind(event.target.value as Kind)}
                                >
                                    {KINDS.map(value => (
                                        <option key={value} value={value}>{POLICY_KINDS[value].label}</option>
                                    ))}
                                </Select>
                            )}
                        </Field>
                        <PlaceField
                            value={place}
                            permission="policy.manage"
                            hint="Covers everything below it."
                            onChange={setPolicyPlace}
                        />
                        {kind === "publication" && <PathField value={pattern} onChange={setPathPattern} />}
                        {restricted && (
                            <>
                                <Field
                                    label="File or folder path"
                                    hint={(
                                        <>
                                            A relative path, such as <code className="font-mono">config/*.yml</code>. A
                                            single <code className="font-mono">.</code> covers everything.
                                        </>
                                    )}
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
                                <Field label="Where the path is">
                                    {links => (
                                        <Select
                                            {...links}
                                            value={reach}
                                            onChange={event => setReach(event.target.value as Reach)}
                                        >
                                            <option value="everywhere">Server files and volumes</option>
                                            <option value="live">Server files</option>
                                            <option value="volume">One volume</option>
                                        </Select>
                                    )}
                                </Field>
                                {reach === "volume" && (
                                    <Field label="Volume">
                                        {links => (
                                            <Input
                                                {...links}
                                                code
                                                value={volume}
                                                maxLength={63}
                                                onChange={event => setVolume(event.target.value)}
                                            />
                                        )}
                                    </Field>
                                )}
                                <Field label="Note (optional)" hint="Why it is protected.">
                                    {links => (
                                        <Input
                                            {...links}
                                            value={note}
                                            maxLength={500}
                                            onChange={event => setNote(event.target.value)}
                                        />
                                    )}
                                </Field>
                            </>
                        )}
                    </>
                )}
                {restricted ? (
                    <Callout>
                        Access requires permission to reveal secrets there. The rule also covers everything
                        inside a protected folder. Removing it requires permission to declassify secrets.
                    </Callout>
                ) : (
                    <>
                        <Field
                            label="Approvals needed"
                            error={valid ? undefined : `Enter a whole number from 0 to ${APPROVAL_LIMIT}.`}
                        >
                            {links => (
                                <Input
                                    {...links}
                                    inputMode="numeric"
                                    className="max-w-24"
                                    value={approvals}
                                    onChange={event => setApprovalCount(event.target.value)}
                                />
                            )}
                        </Field>
                        {quantity === 0 && (
                            <Callout>
                                Lifts what policies above ask for, so nothing needs approval here. Mandatory policies
                                above still apply.
                            </Callout>
                        )}
                        {quantity !== 0 && (
                            <>
                                <ReviewerField
                                    named={named}
                                    chosen={reviewers}
                                    onNamed={setReviewersNamed}
                                    onChosen={ids => setPolicySettings({...settings, reviewers: ids})}
                                />
                                <Checkbox
                                    label="Authors cannot approve their own change"
                                    note="Includes everyone who edited it, and tokens that act for them."
                                    checked={settings.separateAuthors}
                                    onChange={separateAuthors => setPolicySettings({...settings, separateAuthors})}
                                />
                                <Checkbox
                                    label={`Whoever approves cannot also ${POLICY_KINDS[kind].carrier}`}
                                    checked={settings.separatePublisher}
                                    onChange={separatePublisher => setPolicySettings({...settings, separatePublisher})}
                                />
                            </>
                        )}
                        <Checkbox
                            label="Mandatory for everything below"
                            note="More specific policies can ask for more, but never for less."
                            checked={settings.mandatory}
                            onChange={mandatory => setPolicySettings({...settings, mandatory})}
                        />
                        {kind === "administration" && quantity > 0 && (
                            <Callout tone="warning">
                                This also covers changes to policies, including this one. Make sure that enough other
                                people can approve them.
                            </Callout>
                        )}
                    </>
                )}
            </Form>
        </Dialog>
    );
}

interface PathProps {
    readonly value: string;
    readonly onChange: (value: string) => void;
}

function PathField({value, onChange}: PathProps): ReactElement {
    return (
        <Field
            label="Path (optional)"
            hint={(
                <>
                    Limits it to matching files or variables, such as <code className="font-mono">config/**</code>. A
                    single <code className="font-mono">*</code> stays within one folder.
                </>
            )}
        >
            {links => <Input {...links} code value={value} onChange={event => onChange(event.target.value)} />}
        </Field>
    );
}

interface ReviewerProps {
    readonly named: boolean;
    readonly chosen: readonly string[];
    readonly onNamed: (named: boolean) => void;
    readonly onChosen: (reviewers: string[]) => void;
}

const REVIEWER_LIMIT = 50;

function ReviewerField({named, chosen, onNamed, onChosen}: ReviewerProps): ReactElement {
    const {id, holds} = useWorkspace();
    const listable: boolean = holds("access.manage");
    const {data: members, isLoading} = useQuery({...membersQuery(id), enabled: listable && named});
    const absent: number = chosen.filter(person => !members?.some(member => member.userId === person)).length;

    return (
        <div className="grid gap-2">
            <span className="font-medium">Whose approval counts</span>
            <Choice
                label="Whose approval counts"
                value={named ? "named" : "anyone"}
                options={[
                    {value: "anyone", label: "Anyone who may review"},
                    {value: "named", label: "Only these people"},
                ]}
                onChange={value => onNamed(value === "named")}
            />
            {named && (
                <div className="max-h-44 overflow-y-auto rounded-sm bg-sunk px-3 py-2">
                    {members?.map(({userId, name, email}) => (
                        <Checkbox
                            key={userId}
                            label={name}
                            note={email}
                            checked={chosen.includes(userId)}
                            disabled={!chosen.includes(userId) && chosen.length >= REVIEWER_LIMIT}
                            onChange={checked => onChosen(checked
                                ? [...chosen, userId]
                                : chosen.filter(person => person !== userId))}
                        />
                    ))}
                    {!listable && <p className="text-ink-soft">Choosing people needs access to the member list.</p>}
                    {absent > 0 && !isLoading && (
                        <p className="text-ink-soft">
                            {absent === 1 ? "One reviewer named" : `${absent} reviewers named`} here cannot be shown.
                        </p>
                    )}
                </div>
            )}
            {named && <p className="text-note text-ink-mute">They still need permission to review where it applies.</p>}
        </div>
    );
}
