import {useMutation, useQuery, useQueryClient, type UseMutationResult} from "@tanstack/react-query";

import {traceLineage, type ScopeNode} from "@/api/access";
import {api, settle, unwrap, type Schema} from "@/api/client";
import {changesQuery, draftQuery} from "@/api/queries";
import {usePreference} from "@/app/preference";
import {useWorkspace} from "@/app/workspace";
import type {Held} from "@/features/configuration/layers";
import {useCredentialGate} from "@/features/secrets/credential-gate";
import {useToast} from "@/ui/toast";

export type Change = Schema<"Change">;

export interface WorkingDraft {
    /** The open draft that edits go into. Undefined until the first edit. */
    readonly draft: Schema<"Draft"> | undefined;
    readonly changes: readonly Change[];
    readonly select: (draftId: string | undefined) => void;
}

const NO_CHANGES: readonly Change[] = [];

/** Each browser works in one draft at a time, so an edit never asks where it should go. */
export function useDraft(): WorkingDraft {
    const {id, holds} = useWorkspace();
    const [stored, select] = usePreference(`draft.${id}`);
    const enabled: boolean = stored !== undefined && holds("config.read");
    const {data} = useQuery({...draftQuery(id, stored ?? ""), enabled});
    const draft: Schema<"Draft"> | undefined = data?.state === "open" ? data : undefined;
    const changes = useQuery({...changesQuery(id, draft?.id ?? ""), enabled: draft !== undefined});

    return {draft, changes: draft === undefined ? NO_CHANGES : changes.data ?? NO_CHANGES, select};
}

/** The drafted changes that a deployment to one environment leaves out, because it uses only what is published. */
export function listLeftOut(
    changes: readonly Change[],
    node: ScopeNode,
    environmentId: string,
): readonly Change[] {
    const lineage: ReadonlySet<string> = new Set(traceLineage(node).map(({scope}) => scope.id));

    return changes.filter(change => lineage.has(change.scopeId)
        && (change.environmentId === undefined || change.environmentId === environmentId));
}

export interface Edit {
    /** Names a draft created for this edit. */
    readonly title: string;
    readonly change: Schema<"ChangePut">;
    /**
     * What another kind of entry holds at the same path. A path holds one of file, patch, or exclusion, so changing
     * kind also removes the old one.
     */
    readonly replaces?: Held | undefined;
}

/** Deletes a published entry through the draft, or drops a drafted one that was never published. */
async function withdraw(workspaceId: string, draftId: string, held: Held): Promise<void> {
    const {scopeId, environmentId, kind, path, entry, change} = held;

    if (entry === undefined) {
        if (change !== undefined) {
            await settle(api.DELETE("/workspaces/{workspaceId}/drafts/{draftId}/changes/{changeId}", {
                params: {path: {workspaceId, draftId, changeId: change.id}},
            }));
        }

        return;
    }

    await unwrap(api.PUT("/workspaces/{workspaceId}/drafts/{draftId}/changes", {
        params: {path: {workspaceId, draftId}},
        body: {scopeId, ...(environmentId === undefined ? {} : {environmentId}), kind, path, delete: true},
    }));
}

/** What a saved edit became. */
export interface Edited {
    readonly draftId: string;
    readonly change: Change;
}

export function useEdit(): UseMutationResult<Edited, Error, Edit> {
    const {id} = useWorkspace();
    const {draft, select} = useDraft();
    const gate = useCredentialGate();
    const client = useQueryClient();
    const announce = useToast();

    return useMutation({
        mutationFn: async ({title, change, replaces}) => {
            const destination: Schema<"Draft"> = draft ?? await unwrap(api.POST("/workspaces/{workspaceId}/drafts", {
                params: {path: {workspaceId: id}},
                body: {title: title.slice(0, 200)},
            }));

            const params = {path: {workspaceId: id, draftId: destination.id}};

            select(destination.id);

            if (replaces !== undefined && replaces.kind !== change.kind) {
                await withdraw(id, destination.id, replaces);
            }

            const stored: Change = await gate(change, decided => unwrap(api.PUT(
                "/workspaces/{workspaceId}/drafts/{draftId}/changes",
                {params, body: {...change, ...decided}},
            )));

            return {draftId: destination.id, change: stored};
        },
        onSuccess: ({change: {credentials}}, {title}) => announce((credentials?.warnings.length ?? 0) > 0
            ? `${title} added to your draft. It may hold a credential that others can read.`
            : `${title} added to your draft`),
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });
}

export interface PinRequest {
    /** Names a draft created for this change. */
    readonly title: string;
    readonly body: Schema<"TemplateApply">;
}

/** Adds the use of a template version, with values for its variables, and returns the draft's identifier. */
export function usePin(): UseMutationResult<string, Error, PinRequest> {
    const {id} = useWorkspace();
    const {draft, select} = useDraft();
    const gate = useCredentialGate();
    const client = useQueryClient();
    const announce = useToast();

    return useMutation({
        mutationFn: async ({title, body}) => {
            const destination: Schema<"Draft"> = draft ?? await unwrap(api.POST("/workspaces/{workspaceId}/drafts", {
                params: {path: {workspaceId: id}},
                body: {title: title.slice(0, 200)},
            }));

            select(destination.id);

            await gate(body, decided => unwrap(api.PUT("/workspaces/{workspaceId}/drafts/{draftId}/template", {
                params: {path: {workspaceId: id, draftId: destination.id}},
                body: {...body, ...decided},
            })));

            return destination.id;
        },
        onSuccess: (_, {title}) => announce(`${title} added to your draft`),
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });
}

/** Deletes what is held at a scope once the draft is published. */
export function useRemoval(): UseMutationResult<void, Error, Held> {
    const {id} = useWorkspace();
    const {draft, select} = useDraft();
    const client = useQueryClient();
    const announce = useToast();

    return useMutation({
        mutationFn: async held => {
            const destination: Schema<"Draft"> = draft ?? await unwrap(api.POST("/workspaces/{workspaceId}/drafts", {
                params: {path: {workspaceId: id}},
                body: {title: `Remove ${held.path}`.slice(0, 200)},
            }));

            select(destination.id);

            await withdraw(id, destination.id, held);
        },
        onSuccess: (_, {path}) => announce(`Removal of ${path} added to your draft`),
        onError: error => announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });
}

/** Drops one change from the working draft. */
export function useUndo(): UseMutationResult<void, Error, Change> {
    const {id} = useWorkspace();
    const {draft} = useDraft();
    const client = useQueryClient();
    const announce = useToast();

    return useMutation({
        mutationFn: change => settle(api.DELETE("/workspaces/{workspaceId}/drafts/{draftId}/changes/{changeId}", {
            params: {path: {workspaceId: id, draftId: draft?.id ?? "", changeId: change.id}},
        })),
        onSuccess: (_, {path}) => announce(`Change to ${path} dropped from your draft`),
        onError: error => announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });
}

export interface Withdrawal {
    readonly items: readonly Held[];
    /** Drops the drafted changes and keeps what is published, or removes the published entries as well. */
    readonly depth: "draft" | "entry";
}

/** Withdraws several entries together. They share one draft, which is created first if there is none. */
export function useWithdrawal(): UseMutationResult<void, Error, Withdrawal> {
    const {id} = useWorkspace();
    const {draft, select} = useDraft();
    const client = useQueryClient();
    const announce = useToast();

    return useMutation({
        mutationFn: async ({items, depth}) => {
            const destination: Schema<"Draft"> = draft ?? await unwrap(api.POST("/workspaces/{workspaceId}/drafts", {
                params: {path: {workspaceId: id}},
                body: {title: `Remove ${items.length} entries`},
            }));

            select(destination.id);

            for (const held of items) {
                await withdraw(id, destination.id, depth === "entry" ? held : {...held, entry: undefined});
            }
        },
        onSuccess: (_, {items, depth}) => announce(depth === "draft"
            ? `${items.length} changes dropped from your draft`
            : `Removal of ${items.length} entries added to your draft`),
        onError: error => announce(error.message, true),
        onSettled: () => client.invalidateQueries({queryKey: [id, "draft"]}),
    });
}
