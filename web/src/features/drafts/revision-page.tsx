import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useNavigate, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, isCode, unwrap, type Schema} from "@/api/client";
import {loadBytes, revisionQuery, writtenQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ContentView, PayloadView} from "@/features/configuration/item-pane";
import {ScopeLink} from "@/features/fleet/scope-link";
import {OriginSection} from "@/features/loop/origin-section";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {useToast} from "@/ui/toast";

import {useDraft} from "./working-draft";

type Entry = Schema<"Entry">;

function encodeBase64(bytes: Uint8Array): string {
    let binary = "";

    // Spreading a large array into one call exceeds the argument limit.
    for (let start = 0; start < bytes.length; start += 0x8000) {
        binary += String.fromCharCode(...bytes.subarray(start, start + 0x8000));
    }

    return btoa(binary);
}

async function findEarlier(workspaceId: string, entryId: string, revision: number): Promise<Entry | undefined> {
    if (revision === 0) {
        return undefined;
    }

    try {
        const entry: Entry = await unwrap(api.GET("/workspaces/{workspaceId}/entries/{entryId}", {
            params: {path: {workspaceId, entryId}, query: {revision}},
        }));

        return entry.deleted ? undefined : entry;
    } catch (exception) {
        if (isCode(exception, "not_found")) {
            return undefined;
        }

        throw exception;
    }
}

/** Builds the change that returns one entry to what it held before the revision. */
async function reverseEntry(workspaceId: string, entry: Entry, revision: number): Promise<Schema<"ChangePut">> {
    const {id, scopeId, environmentId, kind, path} = entry;
    const key = {scopeId, kind, path, ...(environmentId === undefined ? {} : {environmentId})};
    const earlier: Entry | undefined = await findEarlier(workspaceId, id, revision - 1);

    if (earlier === undefined) {
        return {...key, delete: true};
    }

    const {mandatory, include, exclude, patch, variable, workload, file} = earlier;

    const change: Schema<"ChangePut"> = {
        ...key,
        mandatory,
        include,
        exclude,
        ...(patch === undefined ? {} : {patch}),
        ...(variable === undefined ? {} : {variable}),
        ...(workload === undefined ? {} : {workload}),
    };

    if (file === undefined) {
        return change;
    }

    const {bytes} = await loadBytes(workspaceId, {kind: "entry", entryId: id, revision: revision - 1});

    return {...change, file: {base64: encodeBase64(bytes), executable: file.executable, template: file.template}};
}

export function RevisionPage(): ReactElement {
    const {id, slug, can} = useWorkspace();
    const {number: segment = ""} = useParams({strict: false});
    const number: number = Number.parseInt(segment, 10);
    const {data, error, refetch} = useQuery({...revisionQuery(id, number), enabled: number > 0});
    const written = useQuery({...writtenQuery(id, number), enabled: number > 0});
    const {select} = useDraft();
    const client = useQueryClient();
    const navigate = useNavigate();
    const announce = useToast();

    const reversal = useMutation({
        mutationFn: async (entries: readonly Entry[]) => {
            const draft = await unwrap(api.POST("/workspaces/{workspaceId}/drafts", {
                params: {path: {workspaceId: id}},
                body: {title: `Revert r${number}`},
            }));

            for (const entry of entries) {
                await unwrap(api.PUT("/workspaces/{workspaceId}/drafts/{draftId}/changes", {
                    params: {path: {workspaceId: id, draftId: draft.id}},
                    body: await reverseEntry(id, entry, number),
                }));
            }

            return draft;
        },
        onSuccess: async draft => {
            select(draft.id);

            await navigate({
                to: "/$workspace/drafts/$draftId",
                params: {workspace: slug, draftId: draft.id},
                search: previous => ({env: previous.env}),
            });
        },
        onError: failure => announce(`Could not prepare the revert. ${failure.message}`, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });

    if (error !== null) {
        return <div className="px-4 pt-4 sm:px-8"><Failure error={error} subject="this revision" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    const entries: readonly Entry[] = written.data ?? [];

    const reversible: boolean = entries.length > 0
        && entries.every(({scopeId, environmentId}) => can("config.write", {scopeId, environmentId}));

    return (
        <Page
            title={`Revision r${data.number}`}
            trail={<Link to="/$workspace/changes" params={{workspace: slug}} search={previous => ({env: previous.env})} className="hover:text-ink hover:underline">Changes</Link>}
            summary={(
                <>
                    <span className="block whitespace-pre-wrap text-ink">{data.message}</span>
                    <span className="mt-1 block">Published <Moment at={data.createdAt} /> by {data.author.name}</span>
                </>
            )}
            actions={reversible && (
                <Button icon="revert" busy={reversal.isPending} onClick={() => reversal.mutate(entries)}>
                    Draft a revert
                </Button>
            )}
        >
            {data.move === undefined
                ? (
                    <Section
                        title="What it wrote"
                        note="A revert drafts the previous version of these entries. It never moves a scope back."
                    >
                        {written.error !== null
                            && <Failure error={written.error} subject="its entries" retry={written.refetch} />}
                        {written.isPending && <Pending />}
                        <ol className="border-t border-edge">
                            {entries.map(entry => <WrittenEntry key={entry.id} entry={entry} revision={number} />)}
                        </ol>
                    </Section>
                )
                : <MoveRecord move={data.move} />}
            {entries[0] !== undefined && (
                <OriginSection
                    place={{scopeId: entries[0].scopeId}}
                    path={entries.length === 1 ? entries[0].path : undefined}
                    states={["published"]}
                    matches={change => change.revision === number}
                />
            )}
        </Page>
    );
}

function MoveRecord({move}: {readonly move: Schema<"RevisionMove">}): ReactElement {
    const {scopeId, formerParentId, parentId} = move;

    return (
        <Section
            title="What it moved"
            note="Earlier revisions still resolve with the former home. To move it back, change its home again."
        >
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 gap-y-1.5 border-t border-edge pt-3">
                <dt className="text-ink-mute">Scope</dt>
                <dd><ScopeLink scopeId={scopeId} /></dd>
                <dt className="text-ink-mute">Former home</dt>
                <dd><ScopeLink scopeId={formerParentId ?? ""} /></dd>
                <dt className="text-ink-mute">New home</dt>
                <dd><ScopeLink scopeId={parentId ?? ""} /></dd>
            </dl>
        </Section>
    );
}

interface EntryProps {
    readonly entry: Entry;
    readonly revision: number;
}

function WrittenEntry({entry, revision}: EntryProps): ReactElement {
    const {findEnvironment} = useWorkspace();
    const [open, setExpansion] = useState(false);
    const {id, scopeId, environmentId, kind, path, deleted} = entry;
    const expandable: boolean = !deleted && kind !== "exclusion";

    return (
        <li className="border-b border-rule">
            <div className="flex min-h-11 flex-wrap items-center gap-x-3 py-1.5">
                <Button
                    small
                    tone="quiet"
                    icon={open ? "down" : "right"}
                    disabled={!expandable}
                    aria-expanded={open}
                    aria-label={`Show ${path}`}
                    onClick={() => setExpansion(!open)}
                />
                <span className={`font-mono text-code font-semibold break-all ${deleted ? "line-through" : ""}`}>
                    {kind === "workload" ? "How it runs" : path}
                </span>
                <span className="text-ink-soft">
                    {deleted ? "removed" : kind === "exclusion" ? "excluded" : kind} on <ScopeLink scopeId={scopeId} />
                </span>
                <span className="text-ink-mute">{findEnvironment(environmentId)?.name ?? "All environments"}</span>
                {entry.mandatory && <Icon name="lock" size={14} className="text-ink-mute" />}
            </div>
            {open && (
                <div className="pb-4 sm:pl-10">
                    {kind === "file"
                        ? <ContentView path={path} source={{kind: "entry", entryId: id, revision}} />
                        : <PayloadView payload={entry} />}
                </div>
            )}
        </li>
    );
}
