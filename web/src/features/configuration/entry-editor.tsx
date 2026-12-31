import {useQuery} from "@tanstack/react-query";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {contentQuery, secretsQuery, type ContentSource} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {AssetField} from "@/features/assets/asset-field";
import {useDraft, useEdit} from "@/features/drafts/working-draft";
import {CodeView} from "@/ui/code";
import {Checkbox, Choice, Field, Input, Select, Textarea} from "@/ui/field";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";

import type {Item} from "./items";
import {formatBytes, readReach, type EntryKind, type Held, type Reach} from "./layers";
import {PatchEditor, readRows, writeRows, type Row} from "./patch-editor";
import {ReachField} from "./reach-field";
import {SaveBar, type EditorBody, type Payload} from "./save-bar";
import {WorkloadForm} from "./workload-form";

interface EditorProps {
    readonly node: ScopeNode;
    readonly item: Item;
    readonly kind: EntryKind;
    readonly environment: Environment | undefined;
    readonly effective: Schema<"Effective"> | undefined;
    readonly onClose: () => void;
}

const EVERYWHERE = "";

const TITLES: Readonly<Record<EntryKind, string>> = {
    file: "File",
    asset: "Asset",
    patch: "Patch",
    exclusion: "Exclude",
    variable: "Variable",
    workload: "How it runs",
};

/** Stable, so the heading takes focus once, when the editor replaces what was focused. */
function focusHeading(heading: HTMLHeadingElement | null): void {
    heading?.focus();
}

/** Edits one entry at the viewed scope. Saving adds it to the working draft and changes nothing that is running. */
export function EntryEditor({node, item, kind, environment, effective, onClose}: EditorProps): ReactElement {
    const {environments, name: root, can} = useWorkspace();
    const {scope} = node;
    const [place, setPlaceId] = useState(environment?.id ?? EVERYWHERE);
    const environmentId: string | undefined = place === EVERYWHERE ? undefined : place;

    const rivals: readonly Held[] = item.held.filter(entry => entry.environmentId === environmentId);
    const held: Held | undefined = rivals.find(entry => entry.change?.delete !== true);
    const same: Held | undefined = held?.kind === kind ? held : undefined;
    const [reach, setReachValue] = useState<Reach>(() => readReach(same));
    const edit = useEdit();
    const subject: string = scope.kind === "root" ? root : scope.name;

    function save(payload: Payload): void {
        edit.mutate({
            title: `${item.path} on ${subject}`,
            replaces: held,
            change: {
                scopeId: scope.id,
                kind,
                path: item.path,
                mandatory: reach.mandatory,
                include: [...reach.include],
                exclude: [...reach.exclude],
                ...(environmentId === undefined ? {} : {environmentId}),
                ...payload,
            },
        }, {onSuccess: onClose});
    }

    const shared: EditorBody = {
        node,
        item,
        held: same,
        environmentId,
        effective,
        busy: edit.isPending,
        blocked: reach.incomplete === true,
        onSave: save,
        onClose,
    };

    return (
        <article className="px-4 pt-3 pb-16 sm:px-8">
            <header className="mb-4">
                <p className="text-ink-mute">{TITLES[kind]} on {subject}</p>
                <h2
                    ref={focusHeading}
                    tabIndex={-1}
                    className={kind === "workload" ? "text-lead font-semibold" : "font-mono text-base font-semibold break-all"}
                >
                    {kind === "workload" ? "How it runs" : item.path}
                </h2>
            </header>
            <div className="mb-5 grid gap-4">
                <Field label="Applies to">
                    {links => (
                        <Select
                            {...links}
                            className="max-w-xs"
                            value={place}
                            onChange={event => setPlaceId(event.target.value)}
                        >
                            <option value={EVERYWHERE} disabled={!can("config.write", {scopeId: scope.id})}>
                                All environments
                            </option>
                            {environments.map(option => (
                                <option
                                    key={option.id}
                                    value={option.id}
                                    disabled={!can("config.write", {scopeId: scope.id, environmentId: option.id})}
                                >
                                    {option.name} only
                                </option>
                            ))}
                        </Select>
                    )}
                </Field>
                {scope.kind !== "application" && <ReachField node={node} value={reach} onChange={setReachValue} />}
            </div>
            <EditorBodyView key={place} kind={kind} body={shared} />
            <div className="mt-4 empty:hidden"><Refusal error={edit.error} /></div>
        </article>
    );
}

function EditorBodyView({kind, body}: {readonly kind: EntryKind; readonly body: EditorBody}): ReactElement {
    switch (kind) {
        case "file":
            return <FileLoader body={body} />;
        case "asset":
            return <AssetForm body={body} />;
        case "patch":
            return <PatchForm body={body} />;
        case "variable":
            return <VariableForm body={body} />;
        case "workload":
            return <WorkloadForm body={body} />;
        case "exclusion":
            return (
                <>
                    <Callout>
                        The layers below still hold {body.item.path}. It is left out of new releases from this layer up.
                    </Callout>
                    <SaveBar body={body} onSave={() => body.onSave({})} />
                </>
            );
    }
}

function pickSource({held, item, effective}: EditorBody, draftId: string | undefined): ContentSource | undefined {
    if (held?.change !== undefined && draftId !== undefined) {
        return {kind: "change", draftId, changeId: held.change.id};
    }

    if (held?.entry !== undefined) {
        return {kind: "entry", entryId: held.entry.id};
    }

    // Replacing an inherited file starts from what the application receives today.
    return effective !== undefined && item.file !== undefined && item.file.asset !== true
        ? {kind: "effective", path: item.path, scopeId: effective.applicationId, environmentId: effective.environmentId}
        : undefined;
}

function FileLoader({body}: {readonly body: EditorBody}): ReactElement {
    const {id} = useWorkspace();
    const {draft} = useDraft();
    const source: ContentSource | undefined = pickSource(body, draft?.id);

    const {data, error, refetch} = useQuery({
        ...contentQuery(id, source ?? {kind: "entry", entryId: ""}),
        enabled: source !== undefined,
        // Refetching under an open editor would discard typing.
        staleTime: Infinity,
    });

    if (source === undefined) {
        return <FileForm body={body} text="" size={0} />;
    }

    if (error !== null) {
        return <Failure error={error} subject="this file" retry={refetch} />;
    }

    return data === undefined
        ? <Pending rows={5} label="Loading file" />
        : <FileForm body={body} text={data.text} size={data.bytes.length} />;
}

const SIZE_LIMIT = 1024 * 1024;

interface Upload {
    readonly name: string;
    readonly size: number;
    readonly base64: string;
}

function readUpload(file: File): Promise<Upload> {
    return new Promise((resolve, reject) => {
        const reader = new FileReader();

        reader.onerror = () => reject(reader.error ?? new Error("The file could not be read."));

        reader.onload = () => {
            const address: string = typeof reader.result === "string" ? reader.result : "";

            resolve({name: file.name, size: file.size, base64: address.slice(address.indexOf(",") + 1)});
        };

        reader.readAsDataURL(file);
    });
}

interface FileProps {
    readonly body: EditorBody;
    /** Undefined when the current content is binary. */
    readonly text: string | undefined;
    readonly size: number;
}

function FileForm({body, text, size}: FileProps): ReactElement {
    const {item, held, onSave} = body;
    const current = held?.change?.file ?? held?.entry?.file ?? item.file;
    const [content, setContentText] = useState(text ?? "");
    const [upload, setUploadedFile] = useState<Upload>();
    const [mistake, setMistakeText] = useState<string>();
    const [template, setTemplateFlag] = useState(current?.template ?? false);
    const [executable, setExecutableFlag] = useState(current?.executable ?? false);
    const binary: boolean = text === undefined && upload === undefined;

    function choose(file: File | undefined): void {
        if (file === undefined) {
            return;
        }

        if (file.size > SIZE_LIMIT) {
            setMistakeText(`${file.name} is ${formatBytes(file.size)}. Configuration files are limited to 1 MiB.`);

            return;
        }

        readUpload(file).then(result => {
            setMistakeText(undefined);
            setUploadedFile(result);
        }, () => setMistakeText(`${file.name} could not be read.`));
    }

    function save(): void {
        const flags = {template, executable};

        onSave({file: upload === undefined ? {text: content, ...flags} : {base64: upload.base64, ...flags}});
    }

    return (
        <>
            {upload === undefined && text !== undefined && (
                <CodeView label={`Edit ${item.path}`} path={item.path} value={text} onChange={setContentText} />
            )}
            {binary && <Callout>The current file is binary, {formatBytes(size)}. Upload a file to replace it.</Callout>}
            {upload !== undefined && (
                <Callout>
                    <span className="font-medium text-ink">{upload.name}</span>, {formatBytes(upload.size)}, will become{" "}
                    {item.path}.{" "}
                    <button type="button" className="underline" onClick={() => setUploadedFile(undefined)}>
                        Remove upload
                    </button>
                </Callout>
            )}
            {mistake !== undefined && <p role="alert" className="mt-2 text-fail">{mistake}</p>}
            <div className="mt-4 flex flex-wrap items-start gap-x-8 gap-y-2">
                <Checkbox
                    label="Fill in variables"
                    note={<>Replaces <code className="font-mono">{"${name}"}</code> when deployed</>}
                    checked={template}
                    onChange={setTemplateFlag}
                />
                <Checkbox label="Executable" checked={executable} onChange={setExecutableFlag} />
                <label className="cursor-pointer font-medium underline decoration-edge underline-offset-3 hover:decoration-ink has-focus-visible:outline-2 has-focus-visible:outline-here">
                    Upload a file instead
                    <input type="file" className="sr-only" onChange={event => choose(event.target.files?.[0])} />
                </label>
            </div>
            <SaveBar body={body} blocked={binary} onSave={save} />
        </>
    );
}

function AssetForm({body}: {readonly body: EditorBody}): ReactElement {
    const {node, held, onSave} = body;
    const [reference, setAssetReference] = useState(held?.change?.asset ?? held?.entry?.asset);

    return (
        <>
            <AssetField value={reference} scopeId={node.scope.id} onChange={setAssetReference} />
            <SaveBar
                body={body}
                blocked={reference === undefined}
                onSave={() => reference !== undefined && onSave({
                    asset: {
                        id: reference.id,
                        ...(reference.version === undefined ? {} : {version: reference.version}),
                        executable: reference.executable ?? false,
                    },
                })}
            />
        </>
    );
}

function PatchForm({body}: {readonly body: EditorBody}): ReactElement {
    const {id} = useWorkspace();
    const {item, held, effective, onSave} = body;
    const stored = held?.change?.patch ?? held?.entry?.patch;
    const [rows, setPatchRows] = useState<readonly Row[]>(() => readRows(stored?.operations ?? []));
    const outcome = writeRows(rows);

    const context = useQuery({
        ...contentQuery(id, {
            kind: "effective",
            path: item.path,
            scopeId: effective?.applicationId ?? "",
            environmentId: effective?.environmentId ?? "",
        }),
        enabled: effective !== undefined && item.file !== undefined,
    });

    return (
        <>
            <PatchEditor rows={rows} onChange={setPatchRows} />
            <SaveBar
                body={body}
                blocked={outcome.operations === undefined}
                onSave={() => outcome.operations !== undefined && onSave({patch: {operations: outcome.operations}})}
            />
            {context.data?.text !== undefined && (
                <section aria-label="Current file" className="mt-4">
                    <h3 className="mb-1.5 font-medium">The file as published, for reference</h3>
                    <CodeView label={`Published ${item.path}`} path={item.path} value={context.data.text} />
                </section>
            )}
        </>
    );
}

type SourceKind = "literal" | "secret";

function VariableForm({body}: {readonly body: EditorBody}): ReactElement {
    const {id, holds, findScope} = useWorkspace();
    const {node, item, held, environmentId, onSave} = body;
    const stored = held?.change?.variable ?? held?.entry?.variable ?? item.variable?.source;
    const [kind, setSourceKind] = useState<SourceKind>(stored?.secret === undefined ? "literal" : "secret");
    const [literal, setLiteralText] = useState(stored?.literal ?? "");
    const [secretId, setSecretId] = useState(stored?.secret?.id ?? "");
    const [version, setVersionText] = useState(stored?.secret?.version?.toString() ?? "");
    const secrets = useQuery({...secretsQuery(id), enabled: kind === "secret" && holds("secret.read")});

    const lineage = new Set<string>();

    for (let current: ScopeNode | undefined = node; current !== undefined; current = current.parent) {
        lineage.add(current.scope.id);
    }

    // The server applies the same rule: a secret must reach every place the variable does.
    const usable: readonly Schema<"Secret">[] = (secrets.data ?? []).filter(secret => lineage.has(secret.scopeId)
        && (secret.environmentId === undefined || secret.environmentId === environmentId));

    function save(): void {
        const pinned: number = Number.parseInt(version, 10);

        onSave({
            variable: kind === "literal"
                ? {literal}
                : {secret: {id: secretId, ...(Number.isNaN(pinned) ? {} : {version: pinned})}},
        });
    }

    return (
        <div className="grid max-w-2xl gap-4">
            <Choice
                label="Value source"
                value={kind}
                options={[{value: "literal", label: "Plain value"}, {value: "secret", label: "Secret"}]}
                onChange={setSourceKind}
            />
            {kind === "literal" && (
                <Field label="Value" hint="Anyone who can read this configuration can read it.">
                    {links => (
                        <Textarea
                            {...links}
                            code
                            rows={3}
                            value={literal}
                            onChange={event => setLiteralText(event.target.value)}
                        />
                    )}
                </Field>
            )}
            {kind === "secret" && (
                <>
                    <Field
                        label="Secret"
                        hint="Only secrets on this scope or above it, for the same environments, can be used."
                    >
                        {links => (
                            <Select {...links} value={secretId} onChange={event => setSecretId(event.target.value)}>
                                <option value="" disabled>
                                    {usable.length === 0 && !secrets.isLoading
                                        ? "No usable secrets"
                                        : "Choose a secret"}
                                </option>
                                {usable.map(secret => (
                                    <option key={secret.id} value={secret.id}>
                                        {secret.name} ({findScope(secret.scopeId)?.scope.name})
                                    </option>
                                ))}
                            </Select>
                        )}
                    </Field>
                    <Field label="Version" hint="Leave empty to use the latest version when a release is created.">
                        {links => (
                            <Input
                                {...links}
                                className="max-w-32"
                                inputMode="numeric"
                                pattern="[1-9][0-9]*"
                                placeholder="Latest"
                                value={version}
                                onChange={event => setVersionText(event.target.value.replace(/\D/g, ""))}
                            />
                        )}
                    </Field>
                </>
            )}
            <SaveBar body={body} blocked={kind === "secret" && secretId === ""} onSave={save} />
        </div>
    );
}
