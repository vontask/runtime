import {useQuery} from "@tanstack/react-query";
import {useEffect, useId, useState} from "react";
import type {KeyboardEvent, ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {contentQuery, type ContentSource} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {AssetField} from "@/features/assets/asset-field";
import {useDraft, useEdit} from "@/features/drafts/working-draft";
import {focusPlace} from "@/features/files/file-crumbs";
import {keepPlace, useKeep, useKept, useUnsaved, type FileKeep} from "@/features/files/file-keep";
import {SecretField} from "@/features/secrets/secret-field";
import {CodeView} from "@/ui/code";
import {Checkbox, Choice, Field, Input, Select, Textarea} from "@/ui/field";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";

import type {Item} from "./items";
import {formatBytes, readReach, type EntryKind, type Held, type Reach} from "./layers";
import {PatchEditor, readRows, writeRows, type Row} from "./patch-editor";
import {ReachField} from "./reach-field";
import {EditorArea, SaveBar, type EditorBody, type Payload} from "./save-bar";
import {WorkloadForm} from "./workload-form";

interface EditorProps {
    readonly node: ScopeNode;
    readonly item: Item;
    readonly owner: string;
    /** Says which item is open, and leads to the folders above it. */
    readonly crumbs: ReactElement;
    readonly kind: EntryKind;
    readonly environment: Environment | undefined;
    readonly effective: Schema<"Effective"> | undefined;
    readonly onClose: () => void;
}

const EVERYWHERE = "";

const TITLES: Readonly<Record<EntryKind, string>> = {
    file: "The whole file in",
    asset: "Asset in",
    patch: "Overrides in",
    exclusion: "Leave it out in",
    variable: "Value in",
    workload: "Settings in",
};

/** Edits one entry at the viewed scope. Saving adds it to the working draft and changes nothing that is running. */
export function EntryEditor(props: EditorProps): ReactElement {
    const {node, item, owner, crumbs, kind, environment, effective, onClose} = props;
    const {environments, name: root, can} = useWorkspace();
    const {scope} = node;
    const keep: FileKeep = useKeep();
    const reference: string = useId();
    const [place, setPlaceId] = useKept(owner, "place", () => environment?.id ?? EVERYWHERE);
    const environmentId: string | undefined = place === EVERYWHERE ? undefined : place;

    const rivals: readonly Held[] = item.held.filter(entry => entry.environmentId === environmentId);
    const held: Held | undefined = rivals.find(entry => entry.change?.delete !== true);
    const same: Held | undefined = held?.kind === kind ? held : undefined;
    const [reach, setReachValue] = useKept<Reach>(owner, "reach", () => readReach(same));
    const edit = useEdit();
    const subject: string = scope.kind === "root" ? root : scope.name;

    // The button that opened the editor is gone.
    useEffect(focusPlace, []);

    function choosePlace(next: string): void {
        // What somebody wrote stays. Otherwise the content that the other place holds is loaded.
        if (!keep.unsaved().has(owner)) {
            keep.forget(owner);
            keep.write(owner, "session", {kind, environment});
        }

        setPlaceId(next);
    }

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
        owner,
        held: same,
        environmentId,
        effective,
        busy: edit.isPending,
        blocked: reach.incomplete === true,
        onSave: save,
        onClose,
    };

    return (
        <article className="flex min-h-0 flex-1 flex-col">
            <header className="flex min-h-10 flex-wrap items-center gap-x-3 gap-y-1 border-b border-rule px-3 py-1">
                {crumbs}
                <span className="ml-auto flex flex-wrap items-center gap-2">
                    <label htmlFor={reference} className="text-note text-ink-soft">{TITLES[kind]} {subject} for</label>
                    <Select
                        id={reference}
                        aria-label="Applies to"
                        className="w-44! [&>select]:h-7"
                        value={place}
                        onChange={event => choosePlace(event.target.value)}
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
                </span>
            </header>
            {scope.kind !== "application" && (
                <div className="border-b border-rule px-3 py-2">
                    <ReachField node={node} value={reach} onChange={setReachValue} />
                </div>
            )}
            <EditorBodyView key={place} kind={kind} body={shared} />
            {edit.error !== null && <div className="border-t border-rule px-3 py-2"><Refusal error={edit.error} /></div>}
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
                <EditorArea bar={<SaveBar body={body} onSave={() => body.onSave({})} />}>
                    <Callout>
                        {body.item.path} stays where it is set, and is left out here. The next deployment removes it
                        from the instances.
                    </Callout>
                </EditorArea>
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
        return <div className="px-4"><Failure error={error} subject="this file" retry={refetch} /></div>;
    }

    return data === undefined
        ? <div className="px-4 py-3"><Pending rows={5} label="Loading file" /></div>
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
    const {item, owner, held, busy, blocked, onSave} = body;
    const keep: FileKeep = useKeep();

    const {template: filled = false, executable: runnable = false} = held?.change?.file ?? held?.entry?.file
        ?? item.file ?? {};

    const [content, setContentText] = useKept(owner, "text", () => text ?? "");
    const [upload, setUploadedFile] = useKept<Upload | undefined>(owner, "upload", () => undefined);
    const [template, setTemplateFlag] = useKept(owner, "template", () => filled);
    const [executable, setExecutableFlag] = useKept(owner, "executable", () => runnable);
    const [mistake, setMistakeText] = useState<string>();
    const binary: boolean = text === undefined && upload === undefined && content === "";

    useUnsaved(
        owner,
        upload !== undefined || content !== (text ?? "") || template !== filled || executable !== runnable,
    );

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

    function handleKeys(event: KeyboardEvent): void {
        if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "s") {
            event.preventDefault();

            if (!binary && !busy && !blocked) {
                save();
            }
        }
    }

    return (
        <div className="flex min-h-0 flex-1 flex-col" onKeyDown={handleKeys}>
            <div className="flex flex-wrap items-center gap-x-5 gap-y-1 border-b border-rule px-3 py-1">
                <Checkbox
                    label={<>Fill in variables such as <code className="font-mono text-code">{"${name}"}</code></>}
                    checked={template}
                    onChange={setTemplateFlag}
                />
                <Checkbox label="Executable" checked={executable} onChange={setExecutableFlag} />
                <label className="ml-auto cursor-pointer underline decoration-edge underline-offset-3 hover:decoration-ink has-focus-visible:outline-2 has-focus-visible:outline-here">
                    Upload a file instead
                    <input type="file" className="sr-only" onChange={event => choose(event.target.files?.[0])} />
                </label>
            </div>
            {mistake !== undefined && <p role="alert" className="px-3 py-1.5 text-fail">{mistake}</p>}
            <div className="min-h-0 flex-1">
                {upload === undefined && !binary && (
                    <CodeView
                        fill
                        label={`Edit ${item.path}`}
                        path={item.path}
                        value={content}
                        position={keepPlace(keep, item.path)}
                        onChange={setContentText}
                    />
                )}
                {binary && (
                    <div className="p-3">
                        <Callout>The current file is binary, {formatBytes(size)}. Upload a file to replace it.</Callout>
                    </div>
                )}
                {upload !== undefined && (
                    <div className="p-3">
                        <Callout>
                            <span className="font-medium text-ink">{upload.name}</span>, {formatBytes(upload.size)}, will
                            become {item.path}.{" "}
                            <button type="button" className="underline" onClick={() => setUploadedFile(undefined)}>
                                Remove upload
                            </button>
                        </Callout>
                    </div>
                )}
            </div>
            <SaveBar body={body} blocked={binary} onSave={save} />
        </div>
    );
}

function AssetForm({body}: {readonly body: EditorBody}): ReactElement {
    const {node, owner, held, onSave} = body;
    const stored = held?.change?.asset ?? held?.entry?.asset;
    const [reference, setAssetReference] = useKept(owner, "asset", () => stored);

    useUnsaved(owner, reference !== stored);

    const bar: ReactElement = (
        <SaveBar
            body={body}
            blocked={reference === undefined}
            reason="Choose an asset first."
            onSave={() => reference !== undefined && onSave({
                asset: {
                    id: reference.id,
                    ...(reference.version === undefined ? {} : {version: reference.version}),
                    executable: reference.executable ?? false,
                },
            })}
        />
    );

    return (
        <EditorArea bar={bar}>
            <AssetField value={reference} scopeId={node.scope.id} onChange={setAssetReference} />
        </EditorArea>
    );
}

/** The keys of rows differ each time they are read, so only what somebody wrote is compared. */
function describeRows(rows: readonly Row[]): string {
    return JSON.stringify(rows.map(({op, path, value, guard, expected}) => [op, path, value, guard, expected]));
}

function PatchForm({body}: {readonly body: EditorBody}): ReactElement {
    const {id} = useWorkspace();
    const {item, owner, held, effective, onSave} = body;
    const stored = held?.change?.patch ?? held?.entry?.patch;
    const [initial] = useState<readonly Row[]>(() => readRows(stored?.operations ?? []));
    const [rows, setPatchRows] = useKept<readonly Row[]>(owner, "rows", () => initial);
    const outcome = writeRows(rows);

    useUnsaved(owner, describeRows(rows) !== describeRows(initial));

    const context = useQuery({
        ...contentQuery(id, {
            kind: "effective",
            path: item.path,
            scopeId: effective?.applicationId ?? "",
            environmentId: effective?.environmentId ?? "",
        }),
        enabled: effective !== undefined && item.file !== undefined,
    });

    const bar: ReactElement = (
        <SaveBar
            body={body}
            blocked={outcome.operations === undefined}
            reason="Every row needs a valid path first."
            onSave={() => outcome.operations !== undefined && onSave({patch: {operations: outcome.operations}})}
        />
    );

    return (
        <EditorArea bar={bar}>
            <PatchEditor rows={rows} onChange={setPatchRows} />
            {context.data?.text !== undefined && (
                <section aria-label="Current file" className="mt-4">
                    <h3 className="mb-1.5 font-medium">The file as published, for reference</h3>
                    <CodeView label={`Published ${item.path}`} path={item.path} value={context.data.text} />
                </section>
            )}
        </EditorArea>
    );
}

type SourceKind = "literal" | "secret";

function VariableForm({body}: {readonly body: EditorBody}): ReactElement {
    const {node, item, owner, held, environmentId, onSave} = body;
    const {literal: text = "", secret} = held?.change?.variable ?? held?.entry?.variable ?? item.variable?.source ?? {};
    const source: SourceKind = secret === undefined ? "literal" : "secret";
    const pin: string = secret?.version?.toString() ?? "";
    const [kind, setSourceKind] = useKept<SourceKind>(owner, "source", () => source);
    const [literal, setLiteralText] = useKept(owner, "literal", () => text);
    const [secretId, setSecretId] = useKept(owner, "secret", () => secret?.id ?? "");
    const [version, setVersionText] = useKept(owner, "version", () => pin);

    useUnsaved(
        owner,
        kind !== source || literal !== text || secretId !== (secret?.id ?? "") || version !== pin,
    );

    function save(): void {
        const pinned: number = Number.parseInt(version, 10);

        onSave({
            variable: kind === "literal"
                ? {literal}
                : {secret: {id: secretId, ...(Number.isNaN(pinned) ? {} : {version: pinned})}},
        });
    }

    const bar: ReactElement = (
        <SaveBar
            body={body}
            blocked={kind === "secret" && secretId === ""}
            reason="Choose a secret first."
            onSave={save}
        />
    );

    return (
        <EditorArea bar={bar}>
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
                        <SecretField
                            label="Secret"
                            hint="Secrets that are set here or above, for the same environments, can be used."
                            node={node}
                            environmentId={environmentId}
                            value={secretId}
                            onChange={setSecretId}
                        />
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
            </div>
        </EditorArea>
    );
}
