import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {contentRetentionQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {RetentionPreview} from "@/features/assets/retention-preview";
import {countDays, describeLimits, LONGEST, readLimit} from "@/features/assets/retention-text";
import {needsApproval, ProposeDialog} from "@/features/governance/propose-dialog";
import {RetentionSection} from "@/features/history/integrity-panel";
import {Button} from "@/ui/button";
import {Dialog, Form} from "@/ui/dialog";
import {Field, Input} from "@/ui/field";
import {Callout, Failure, Pending} from "@/ui/notice";
import {SettingRow, SettingsSection} from "@/ui/settings-layout";
import {useToast} from "@/ui/toast";

type Rule = Schema<"ContentRetention">;

/** How long the workspace keeps assets and audit records. */
export function RetentionPanel(): ReactElement {
    const {id, can} = useWorkspace();
    const {data, error, refetch} = useQuery(contentRetentionQuery(id));
    const [editing, setEditorOpen] = useState(false);

    return (
        <>
            <SettingsSection
                title="Assets"
                note="Unused uploads are deleted. Running releases, and those needed to roll back, are kept."
                actions={can("policy.manage") && data !== undefined && (
                    <Button onClick={() => setEditorOpen(true)}>Change asset retention</Button>
                )}
            >
                {error !== null && <Failure error={error} subject="the asset retention" retry={refetch} />}
                {data === undefined && error === null && <Pending rows={3} />}
                {data !== undefined && (
                    <>
                        <SettingRow label="Releases" note="For each application and environment.">
                            <span>{describeLimits(data.releaseCount, data.releaseDays)}</span>
                        </SettingRow>
                        <SettingRow label="Revisions">
                            <span>{describeLimits(data.revisionCount, data.revisionDays)}</span>
                        </SettingRow>
                        <SettingRow label="Unused assets" note="Time before they are deleted.">
                            <span>{countDays(data.graceDays)}</span>
                        </SettingRow>
                    </>
                )}
                {editing && data !== undefined && <RuleDialog held={data} onClose={() => setEditorOpen(false)} />}
            </SettingsSection>
            {can("audit.read") && <RetentionSection chain={id} title="Audit records" />}
        </>
    );
}

interface DialogProps {
    readonly held: Rule;
    readonly onClose: () => void;
}

interface LimitProps {
    readonly label: string;
    readonly value: string;
    readonly error: string | undefined;
    readonly onChange: (value: string) => void;
}

function LimitField({label, value, error, onChange}: LimitProps): ReactElement {
    return (
        <Field label={label} error={error}>
            {links => (
                <Input
                    {...links}
                    inputMode="numeric"
                    className="max-w-28"
                    value={value}
                    onChange={event => onChange(event.target.value)}
                />
            )}
        </Field>
    );
}

const LIMITS = [
    {key: "releaseCount", label: "Newest releases to keep, for each application and environment", kind: "count"},
    {key: "releaseDays", label: "Days to keep releases", kind: "period"},
    {key: "revisionCount", label: "Newest revisions to keep", kind: "count"},
    {key: "revisionDays", label: "Days to keep revisions", kind: "period"},
    {key: "graceDays", label: "Days to keep an unused asset", kind: "grace"},
] as const;

function RuleDialog({held, onClose}: DialogProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const announce = useToast();

    const [typed, setTypedLimits] = useState<Readonly<Record<keyof Rule, string>>>({
        releaseCount: String(held.releaseCount ?? ""),
        releaseDays: String(held.releaseDays ?? ""),
        revisionCount: String(held.revisionCount ?? ""),
        revisionDays: String(held.revisionDays ?? ""),
        graceDays: String(held.graceDays),
    });

    const rule: Rule = {
        releaseCount: readLimit(typed.releaseCount, "count"),
        releaseDays: readLimit(typed.releaseDays, "period"),
        revisionCount: readLimit(typed.revisionCount, "count"),
        revisionDays: readLimit(typed.revisionDays, "period"),
        graceDays: readLimit(typed.graceDays, "grace") ?? Number.NaN,
    };

    const valid: boolean = LIMITS.every(({key}) => !Number.isNaN(rule[key]));
    const changed: boolean = LIMITS.some(({key}) => rule[key] !== held[key]);

    const mutation = useMutation({
        mutationFn: () => unwrap(api.PUT("/workspaces/{workspaceId}/retention", {
            params: {path: {workspaceId: id}},
            body: rule,
        })),
        onSuccess: () => {
            announce("Asset retention changed");

            onClose();
        },
        onSettled: () => client.invalidateQueries({queryKey: contentRetentionQuery(id).queryKey}),
    });

    if (needsApproval(mutation.error)) {
        return (
            <ProposeDialog
                subject={{kind: "change", change: {action: "content_retention.update", contentRetention: rule}}}
                refusal={mutation.error}
                onClose={onClose}
            />
        );
    }

    return (
        <Dialog open title="Change asset retention" onClose={onClose}>
            <Form
                action="Change asset retention"
                tone="danger"
                busy={mutation.isPending}
                blocked={!valid || !changed}
                error={mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                <p className="text-ink-soft">
                    Leave both limits of a pair empty to keep everything. When both are set, either one is enough to
                    keep a release or revision.
                </p>
                {LIMITS.map(({key, label, kind}) => (
                    <LimitField
                        key={key}
                        label={label}
                        value={typed[key]}
                        error={Number.isNaN(rule[key])
                            ? `Enter a whole number from 1 to ${LONGEST[kind].toLocaleString("en-AU")}.`
                            : undefined}
                        onChange={value => setTypedLimits(previous => ({...previous, [key]: value}))}
                    />
                ))}
                {valid && changed && (
                    <Callout tone="warning">
                        <p className="font-semibold">What this would remove</p>
                        <RetentionPreview rule={rule} />
                        <p>Deleted content cannot be restored, only uploaded again.</p>
                    </Callout>
                )}
            </Form>
        </Dialog>
    );
}
