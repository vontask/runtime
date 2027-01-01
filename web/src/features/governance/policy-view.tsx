import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {effectivePolicyQuery, policiesQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Button} from "@/ui/button";
import {Field, Input} from "@/ui/field";
import {Cell, Ledger} from "@/ui/ledger";
import {Failure, Pending} from "@/ui/notice";
import {Section} from "@/ui/page";
import {Glyph} from "@/ui/status";

import {AddPolicy} from "./add-policy";
import {useDirectory} from "./directory";
import {LoopTable} from "./loop-table";
import {PolicyPlace} from "./policy-place";
import {PolicyTable} from "./policy-table";
import {APPROVAL_KINDS, describeDetection, describeLoop, nameReviewers, POLICY_KINDS, type PersonNames} from "./policy-text";

type Source = Schema<"PolicySource">;
type Kind = Schema<"PolicyKind">;

const REASONS: Readonly<Record<Schema<"PolicyReason">, string>> = {
    most_specific: "Closest to this place",
    mandatory: "Mandatory from above",
    replaced: "Replaced by a closer policy",
    added: "Adds its rules",
};

/** What a scope asks for, where each requirement comes from, and the policies it holds itself. */
export function PolicyView({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, environment, can} = useWorkspace();
    const {names} = useDirectory();
    const policies = useQuery(policiesQuery(id));
    const [path, setCheckedPath] = useState<string>();
    const [looped, setLoopedPath] = useState<string>();
    const {scope} = node;
    const place = {scopeId: scope.id, environmentId: environment?.id};
    const held = policies.data?.filter(policy => policy.scopeId === scope.id) ?? [];

    const patterned: boolean = policies.data?.some(({kind, path: limit}) =>
        kind === "publication" && limit !== undefined) ?? false;

    return (
        <>
            <Section
                title={environment === undefined ? "In effect" : `In effect in ${environment.name}`}
                note={environment === undefined
                    ? "What applies in any environment. Choose one to see only its policies."
                    : "What a change here has to meet, and which policy asks for it."}
            >
                {APPROVAL_KINDS.map(kind => (
                    <EffectiveKind
                        key={kind}
                        kind={kind}
                        scopeId={scope.id}
                        environmentId={environment?.id}
                        path={kind === "publication" ? path : undefined}
                        names={names}
                    >
                        {kind === "publication" && patterned && <PathCheck path={path} onCheck={setCheckedPath} />}
                    </EffectiveKind>
                ))}
                <EffectiveSettings kind="loop" scopeId={scope.id} environmentId={environment?.id} path={looped}>
                    {policies.data?.some(({kind, path: limit}) => kind === "loop" && limit !== undefined) === true
                        && <PathCheck path={looped} onCheck={setLoopedPath} />}
                </EffectiveSettings>
                <EffectiveSettings kind="detection" scopeId={scope.id} environmentId={environment?.id} />
            </Section>
            <Section
                title="Held here"
                actions={can("policy.manage", place) && <AddPolicy place={place} />}
            >
                {policies.error !== null
                    && <Failure error={policies.error} subject="policies" retry={policies.refetch} />}
                {policies.isPending && <Pending rows={2} />}
                {policies.isSuccess && held.length === 0 && (
                    <p className="py-2 text-ink-mute">
                        No policies are set here. Requirements here come from policies above.
                    </p>
                )}
                {held.length > 0 && <PolicyTable policies={held} />}
            </Section>
        </>
    );
}

function summarise(sources: readonly Source[], detail: string): string {
    const demanding: number = sources.filter(({policy, applies}) => applies && policy.settings.approvals > 0).length;

    if (demanding === 0) {
        return `Nothing needs approval before ${detail}.`;
    }

    if (demanding === 1) {
        return `Applies before ${detail}.`;
    }

    return `${demanding === 2 ? "Both" : `All ${demanding}`} have to be met before ${detail}.`;
}

interface KindProps {
    readonly kind: Kind;
    readonly scopeId: string;
    readonly environmentId: string | undefined;
    readonly path: string | undefined;
    readonly names: PersonNames;
    readonly children: ReactNode;
}

function EffectiveKind({kind, scopeId, environmentId, path, names, children}: KindProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(effectivePolicyQuery(id, {kind, scopeId, environmentId, path}));
    const {label, detail} = POLICY_KINDS[kind];

    return (
        <section className="mt-6 first:mt-3">
            <h3 className="font-semibold">{label}</h3>
            {data !== undefined && <p className="text-ink-soft">{summarise(data.sources, detail)}</p>}
            {data === undefined && error === null && <Pending rows={1} />}
            {error !== null && <Failure error={error} subject="what applies here" retry={refetch} />}
            {children}
            {data !== undefined && data.sources.length > 0 && (
                <div className="mt-2">
                    <Ledger
                        label={`${label} policies in effect`}
                        columns={["Set on", "Approvals", "From", "Authors", "Approvers", "Why"]}
                    >
                        {data.sources.map(source => (
                            <SourceRow key={source.policy.id} source={source} names={names} />
                        ))}
                    </Ledger>
                </div>
            )}
        </section>
    );
}

interface SettingsProps extends Pick<KindProps, "scopeId" | "environmentId"> {
    readonly kind: "loop" | "detection";
    readonly path?: string | undefined;
    readonly children?: ReactNode;
}

function describeCombined(kind: SettingsProps["kind"], {loop, detection}: Schema<"EffectivePolicy">): string {
    if (kind === "loop") {
        return loop === undefined ? "No policy handles live changes for every file here." : describeLoop(loop);
    }

    return detection === undefined ? "Only built-in detection applies here." : describeDetection(detection);
}

/** These kinds ask for no approval, so their combined settings replace the columns about approval. */
function EffectiveSettings({kind, scopeId, environmentId, path, children}: SettingsProps): ReactElement {
    const {id} = useWorkspace();

    const {data, error, refetch} = useQuery(
        effectivePolicyQuery(id, {kind, scopeId, environmentId, path}),
    );

    return (
        <section className="mt-6">
            <h3 className="font-semibold">{POLICY_KINDS[kind].label}</h3>
            {data !== undefined && <p className="text-ink-soft">{describeCombined(kind, data)}</p>}
            {data === undefined && error === null && <Pending rows={1} />}
            {error !== null && <Failure error={error} subject="what applies here" retry={refetch} />}
            {children}
            {data !== undefined && data.sources.length > 0 && (
                <div className="mt-2">
                    <Ledger label={`${POLICY_KINDS[kind].label} policies in effect`} columns={["Set on", "Why"]}>
                        {data.sources.map(({policy, applies, reason}) => (
                            <tr key={policy.id} className={applies ? "" : "text-ink-mute"}>
                                <Cell>
                                    <span className="inline-flex items-baseline gap-2">
                                        <Glyph tone={applies ? "settled" : "idle"} />
                                        <PolicyPlace policy={policy} />
                                    </span>
                                </Cell>
                                <Cell label="Why">{REASONS[reason]}</Cell>
                            </tr>
                        ))}
                    </Ledger>
                </div>
            )}
            {data !== undefined && data.loop !== undefined && (
                <details className="mt-3">
                    <summary className="min-h-6 cursor-pointer text-ink-soft hover:text-ink">
                        Every setting and the policy behind it
                    </summary>
                    <div className="mt-2"><LoopTable effective={data} /></div>
                </details>
            )}
        </section>
    );
}

interface RowProps {
    readonly source: Source;
    readonly names: PersonNames;
}

/** A policy that was replaced stays visible, because its absence would be harder to explain than its presence. */
function SourceRow({source: {policy, applies, reason}, names}: RowProps): ReactElement {
    const {approvals, reviewers, separateAuthors, separatePublisher} = policy.settings;

    return (
        <tr className={applies ? "" : "text-ink-mute"}>
            <Cell>
                <span className="inline-flex items-baseline gap-2">
                    <Glyph tone={applies ? "settled" : "idle"} />
                    <PolicyPlace policy={policy} />
                </span>
            </Cell>
            <Cell label="Approvals">
                <span className={applies ? "" : "line-through"}>{approvals === 0 ? "None" : approvals}</span>
            </Cell>
            <Cell label="From">
                {approvals > 0 && <span className="inline-block first-letter:uppercase">{nameReviewers(reviewers, names)}</span>}
            </Cell>
            <Cell label="Authors">{approvals > 0 && (separateAuthors ? "Do not count" : "Count")}</Cell>
            <Cell label="Approvers">
                {approvals > 0 && (separatePublisher ? `Cannot ${POLICY_KINDS[policy.kind].carrier}` : "No limits")}
            </Cell>
            <Cell label="Why">{REASONS[reason]}</Cell>
        </tr>
    );
}

interface CheckProps {
    readonly path: string | undefined;
    readonly onCheck: (path: string | undefined) => void;
}

/** Policies limited to a path only show up when a path is asked about. */
function PathCheck({path, onCheck}: CheckProps): ReactElement {
    const [text, setPathText] = useState(path ?? "");

    return (
        <form
            className="mt-2 flex max-w-xl items-end gap-2"
            onSubmit={event => {
                event.preventDefault();

                onCheck(text.trim() === "" ? undefined : text.trim());
            }}
        >
            <div className="min-w-0 flex-1">
                <Field label="Check a file or variable, because some policies cover only certain ones">
                    {links => (
                        <Input {...links} code value={text} onChange={event => setPathText(event.target.value)} />
                    )}
                </Field>
            </div>
            <Button type="submit">Check</Button>
        </form>
    );
}
