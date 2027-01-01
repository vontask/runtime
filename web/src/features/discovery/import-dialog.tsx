import {useMutation, useQueryClient} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {api, ApiError, isCode, unwrap, type Schema} from "@/api/client";
import {refreshResources} from "@/api/refresh";
import {useWorkspace} from "@/app/workspace";
import {useDraft} from "@/features/drafts/working-draft";
import {countNoun} from "@/features/groups/group-text";
import {describePath} from "@/features/scopes/place-field";
import {Dialog, Form} from "@/ui/dialog";
import {Checkbox, Field, Input, Select} from "@/ui/field";
import {Callout} from "@/ui/notice";

import {countOthers, findShared, type FoundFile} from "./file-text";
import {needsUpload, OutcomeList} from "./outcome-list";
import {FILE_LIMIT} from "./review-dialog";

type Outcome = Schema<"FileOutcome">;

/** What an import can have changed. */
const AFFECTED: ReadonlySet<string> = new Set(["discovery", "draft", "asset", "audit"]);

interface DialogProps {
    readonly files: readonly FoundFile[];
    readonly onDone: () => void;
    readonly onClose: () => void;
}

/** When nothing could be imported, the refusal lists the reason for every file. */
export function readOutcomes(error: unknown): readonly Outcome[] {
    const listed: unknown = error instanceof ApiError && isCode(error, "nothing_imported")
        ? error.details["items"]
        : undefined;

    return Array.isArray(listed) ? listed as readonly Outcome[] : [];
}

/** Puts discovered files into a draft, for their own applications or for everything beneath a shared scope. */
export function ImportDialog({files, onDone, onClose}: DialogProps): ReactElement {
    const {id, slug, name, can, findScope, findEnvironment} = useWorkspace();
    const {draft, select} = useDraft();
    const client = useQueryClient();
    const navigate = useNavigate();
    const applications: ReadonlySet<string> = new Set(files.map(file => file.applicationId));
    const present: ReadonlySet<string> = new Set(files.map(file => file.environmentId));
    const [shared] = present.size === 1 ? [...present] : [undefined];
    const [scopeId, setTargetScope] = useState("");
    const [environmentId, setTargetEnvironment] = useState(shared ?? "");

    const [title, setDraftTitle] = useState(
        files.length === 1 ? `Import ${files[0]?.path}` : "Import discovered files",
    );

    const [template, setReferencesKept] = useState(false);
    const [separate, setDraftSeparate] = useState(false);
    const place = {environmentId: environmentId || undefined};
    const draftId: string | undefined = separate ? undefined : draft?.id;
    const subject: string = files.length === 1 ? files[0]?.path ?? "" : countNoun(files.length, "file");

    const scopes: readonly ScopeNode[] = findShared([...applications].map(findScope))
        .filter(({scope}) => scope.kind !== "application" && can("config.write", {scopeId: scope.id, ...place}));

    const permitted: boolean = scopeId === ""
        ? [...applications].every(application => can("config.write", {scopeId: application, ...place}))
        : scopes.some(({scope}) => scope.id === scopeId);

    const others: number = scopeId === "" ? 0 : countOthers(findScope(scopeId), applications);
    const imported: string = files.length === 1 ? "it" : "them";

    const mutation = useMutation({
        mutationFn: () => unwrap(api.POST("/workspaces/{workspaceId}/discovery/imports", {
            params: {path: {workspaceId: id}},
            body: {
                fileIds: files.map(file => file.id),
                ...(draftId === undefined ? {title: title.trim()} : {draftId}),
                ...(scopeId === "" ? {} : {scopeId}),
                ...(environmentId === "" ? {} : {environmentId}),
                template,
            },
        })),
        // Later edits belong with the files, so they continue in the same draft.
        onSuccess: result => {
            if (result.draftId !== undefined) {
                select(result.draftId);
            }
        },
        onSettled: () => refreshResources(client, id, resource => AFFECTED.has(resource)),
    });

    const refusals: readonly Outcome[] = readOutcomes(mutation.error);

    if (mutation.data !== undefined) {
        const {items, draftId: target} = mutation.data;
        const imported: number = items.filter(item => item.accepted).length;
        const uploading: number = items.filter(needsUpload).length;
        const refused: number = items.length - imported - uploading;

        const leave = (): void => {
            onClose();
            onDone();
        };

        const remainder: readonly string[] = [
            ...(uploading > 0 && imported > 0 ? [`${countNoun(uploading, "file")} uploading first.`] : []),
            ...(refused > 0 ? [`${countNoun(refused, "file")} refused.`] : []),
        ];

        return (
            <Dialog
                open
                title={imported === 0
                    ? `${countNoun(uploading, "file")} uploading first`
                    : `${countNoun(imported, "file")} added to a draft`}
                summary={remainder.length > 0 && remainder.join(" ")}
                onClose={leave}
            >
                <Form
                    action={imported === 0 || target === undefined ? "Done" : "Open the draft"}
                    busy={false}
                    error={null}
                    dismissal="Stay here"
                    {...(imported === 0 || target === undefined ? {} : {onCancel: leave})}
                    onSubmit={() => {
                        leave();

                        if (imported === 0 || target === undefined) {
                            return;
                        }

                        void navigate({
                            to: "/$workspace/drafts/$draftId",
                            params: {workspace: slug, draftId: target},
                            search: previous => ({env: previous.env}),
                        });
                    }}
                >
                    <p>
                        {imported === 0
                            ? "Nothing has been added to a draft yet. Import the files again once their list says "
                                + "that the upload is done."
                            : "Nothing has been published yet. Until a deployment includes the files, they stay on "
                                + "their instances as they are."}
                    </p>
                    <OutcomeList files={files} outcomes={items} />
                </Form>
            </Dialog>
        );
    }

    return (
        <Dialog
            open
            title={files.length === 1 ? "Import this file" : `Import ${files.length} files`}
            summary={files.length === 1 && <span className="font-mono text-code break-all">{subject}</span>}
            onClose={onClose}
        >
            <Form
                action="Add to draft"
                busy={mutation.isPending}
                blocked={!permitted || files.length > FILE_LIMIT || (draftId === undefined && title.trim() === "")}
                error={refusals.length > 0 ? null : mutation.error}
                onSubmit={() => mutation.mutate()}
                onCancel={onClose}
            >
                {refusals.length > 0 && (
                    <div role="alert">
                        <Callout tone="warning">None of the files could be imported.</Callout>
                        <div className="mt-3"><OutcomeList files={files} outcomes={refusals} /></div>
                    </div>
                )}
                <div className="grid gap-4 sm:grid-cols-2">
                    <Field label="Belongs to">
                        {links => (
                            <Select {...links} value={scopeId} onChange={event => setTargetScope(event.target.value)}>
                                <option value="">
                                    {applications.size === 1 ? "Its own application" : "Each file’s own application"}
                                </option>
                                {scopes.map(node => (
                                    <option key={node.scope.id} value={node.scope.id}>
                                        {describePath(node, name)}
                                    </option>
                                ))}
                            </Select>
                        )}
                    </Field>
                    <Field
                        label="Environment"
                        hint={shared === undefined ? "The files come from several environments." : undefined}
                    >
                        {links => (
                            <Select
                                {...links}
                                value={environmentId}
                                onChange={event => {
                                    setTargetEnvironment(event.target.value);
                                    setTargetScope("");
                                }}
                            >
                                {shared !== undefined && (
                                    <option value={shared}>
                                        {findEnvironment(shared)?.name ?? "Their environment"}
                                    </option>
                                )}
                                <option value="">All environments</option>
                            </Select>
                        )}
                    </Field>
                </div>
                <p role="status" className={others > 0 ? "text-warn" : "text-ink-soft"}>
                    {others > 0
                        ? `Up to ${countNoun(others, "other application")} would receive ${imported} as well.`
                        : `No other application receives ${imported}.`}
                    {environmentId === "" && " Instances in all environments are affected."}
                </p>
                {!permitted && (
                    <Callout tone="warning">You may not edit the configuration of this destination.</Callout>
                )}
                {files.length > FILE_LIMIT && (
                    <Callout tone="warning">Choose at most {FILE_LIMIT} files at once.</Callout>
                )}
                {draft !== undefined && (
                    <Checkbox
                        label="Start a new draft"
                        note={<>Otherwise the files join “{draft.title}”, the draft that you are working on.</>}
                        checked={separate}
                        onChange={setDraftSeparate}
                    />
                )}
                {draftId === undefined && (
                    <Field label="Draft title">
                        {links => (
                            <Input
                                {...links}
                                maxLength={200}
                                value={title}
                                onChange={event => setDraftTitle(event.target.value)}
                            />
                        )}
                    </Field>
                )}
                <Checkbox
                    label={<>Resolve references such as <code className="font-mono text-code">{"${name}"}</code></>}
                    note="Without this, such text is kept exactly as it is on the instance."
                    checked={template}
                    onChange={setReferencesKept}
                />
            </Form>
        </Dialog>
    );
}
