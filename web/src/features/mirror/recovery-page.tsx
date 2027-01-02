import {useInfiniteQuery, useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import {api, unwrap, type Schema} from "@/api/client";
import {mirrorItemsQuery, mirrorRecoveryQuery, securityQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {Renewal} from "@/features/identity/renewal";
import {Button} from "@/ui/button";
import {Copy} from "@/ui/copy";
import {Dialog, Form} from "@/ui/dialog";
import {Select} from "@/ui/field";
import {Cell, Ledger, More} from "@/ui/ledger";
import {Callout, Failure, Pending, Refusal} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {Status, type StatusTone} from "@/ui/status";
import {useToast} from "@/ui/toast";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {recoveryActions, recoveryTone} from "./mirror-state";

type Item = Schema<"MirrorRecoveryItem">;
type Filter = "all" | Schema<"MirrorRecoveryItemStatus">;
type Step = "execute" | "resume" | "skip" | "cancel";

const STEPS: Readonly<Record<Step, string>> = {
    execute: "Recovery started",
    resume: "Recovery resumed",
    skip: "Recovery resumed without the missing items",
    cancel: "Recovery cancelled",
};

const TONES: Readonly<Record<Item["status"], StatusTone>> = {
    planned: "idle",
    missing: "warning",
    applied: "settled",
    skipped: "idle",
    failed: "failed",
};

export function RecoveryPage(): ReactElement {
    const {id: workspaceId, slug} = useWorkspace();
    const {recoveryId = ""} = useParams({strict: false});
    const query = useQuery(mirrorRecoveryQuery(workspaceId, recoveryId));
    const security = useQuery(securityQuery);
    const [skipping, setSkipping] = useState(false);
    const client = useQueryClient();
    const announce = useToast();

    const action = useMutation({
        mutationFn: (step: Step) => {
            const params = {path: {workspaceId, recoveryId}};

            switch (step) {
                case "execute":
                    return unwrap(api.POST("/workspaces/{workspaceId}/mirror-recoveries/{recoveryId}/execute", {
                        params,
                    }));
                case "cancel":
                    return unwrap(api.POST("/workspaces/{workspaceId}/mirror-recoveries/{recoveryId}/cancel", {
                        params,
                    }));
                default:
                    return unwrap(api.POST("/workspaces/{workspaceId}/mirror-recoveries/{recoveryId}/resume", {
                        params,
                        body: {skipMissing: step === "skip"},
                    }));
            }
        },
        onSuccess: async (_recovery, step) => {
            announce(STEPS[step]);
            setSkipping(false);

            await client.invalidateQueries({queryKey: [workspaceId, "mirror_recovery"]});
        },
    });

    if (query.error !== null && query.data === undefined) {
        return (
            <div className="px-4 pt-4 sm:px-8">
                <Failure error={query.error} subject="this recovery" retry={query.refetch} />
            </div>
        );
    }

    if (query.data === undefined) {
        return <div className="px-4 pt-7 sm:px-8"><Pending rows={6} /></div>;
    }

    const recovery = query.data;
    const {source} = recovery;
    const allowed = recoveryActions(recovery);
    const stale: boolean = security.data?.fresh === false;

    return (
        <Page
            title={recovery.dryRun ? "Recovery plan" : "Recovery"}
            trail={(
                <Link
                    to="/$workspace/settings/$section"
                    params={{workspace: slug, section: "mirror"}}
                    search={previous => ({env: previous.env})}
                    className="hover:text-ink hover:underline"
                >
                    Git mirror
                </Link>
            )}
            summary={(
                <>
                    <span className="mr-2"><Status tone={recoveryTone(recovery.state)}><span className="capitalize">{recovery.state}</span></Status></span>
                    {recovery.dryRun && "Nothing has been created in this workspace."}
                </>
            )}
            actions={(
                <>
                    {allowed.execute && (
                        <Button
                            tone="primary"
                            icon="start"
                            disabled={stale}
                            busy={action.isPending && action.variables === "execute"}
                            onClick={() => action.mutate("execute")}
                        >
                            Execute recovery
                        </Button>
                    )}
                    {allowed.resume && (
                        <Button
                            tone="primary"
                            icon="restart"
                            disabled={stale}
                            busy={action.isPending && action.variables === "resume"}
                            onClick={() => action.mutate("resume")}
                        >
                            Resume
                        </Button>
                    )}
                    {allowed.resume && recovery.missing > 0 && (
                        <Button disabled={stale} onClick={() => setSkipping(true)}>Resume without missing items</Button>
                    )}
                    {allowed.cancel && (
                        <Button
                            tone="quiet"
                            busy={action.isPending && action.variables === "cancel"}
                            onClick={() => action.mutate("cancel")}
                        >
                            Cancel recovery
                        </Button>
                    )}
                </>
            )}
        >
            {stale && (allowed.execute || allowed.resume) && (
                <Renewal>You signed in a while ago. Sign in again to continue this recovery.</Renewal>
            )}
            <p className="break-all">
                <span className="font-mono text-code">{recovery.url}</span>, branch {recovery.branch}
                {recovery.commit !== undefined && (
                    <>, commit <span className="font-mono text-code">{recovery.commit}</span></>
                )}
            </p>
            {source !== undefined && (
                <p className="text-ink-soft">Workspace {source.name} at revision {source.revision}.</p>
            )}
            <p className="mt-3 text-ink-soft">
                {recovery.total} items: {recovery.applied} applied, {recovery.missing} missing,{" "}
                {recovery.skipped} skipped, {recovery.failed} failed.
            </p>
            {recovery.code !== undefined && (
                <div className="mt-4 max-w-3xl">
                    <Callout tone="warning">
                        <span className="font-mono text-code">{recovery.code}</span>
                        {recovery.message !== undefined && <>: {recovery.message}</>}
                    </Callout>
                </div>
            )}
            {action.error !== null && !skipping && (
                <div className="mt-4 max-w-3xl"><Refusal error={action.error} /></div>
            )}
            {recovery.state === "waiting" && (
                <div className="mt-4 max-w-3xl">
                    <Callout tone="warning">
                        Supply the missing items listed below, then resume. Create each{" "}
                        <Link to="/$workspace/secrets" params={{workspace: slug}} className="underline">secret</Link>
                        {" "}under exactly the listed name at the listed scope and environment. Upload each{" "}
                        <Link to="/$workspace/assets" params={{workspace: slug}} className="underline">asset</Link>
                        {" "}there again from the exact file with the listed SHA-256 digest.
                    </Callout>
                </div>
            )}
            {recovery.draftId !== undefined && (
                <div className="mt-4 max-w-3xl">
                    <Callout>
                        The recovered configuration is in a draft, which Runtime never publishes by itself.{" "}
                        <Link
                            to="/$workspace/drafts/$draftId"
                            params={{workspace: slug, draftId: recovery.draftId}}
                            search={previous => ({env: previous.env})}
                            className="font-medium underline"
                        >
                            Review the draft
                        </Link>
                    </Callout>
                </div>
            )}
            <div className="mt-6">
                <ItemList key={recovery.state} recoveryId={recovery.id} waiting={recovery.state === "waiting"} />
            </div>
            {skipping && (
                <Dialog open title="Resume without the missing items?" onClose={() => setSkipping(false)}>
                    <Form
                        action="Resume without them"
                        tone="danger"
                        busy={action.isPending}
                        error={action.error}
                        onSubmit={() => action.mutate("skip")}
                        onCancel={() => setSkipping(false)}
                    >
                        <p>
                            Every entry that needs a missing secret or asset is left out of the draft. The draft may not
                            be valid until somebody completes it.
                        </p>
                    </Form>
                </Dialog>
            )}
        </Page>
    );
}

function ItemList({recoveryId, waiting}: {readonly recoveryId: string; readonly waiting: boolean}): ReactElement {
    const {id} = useWorkspace();
    const [filter, setFilter] = useState<Filter>(waiting ? "missing" : "all");
    const query = useInfiniteQuery(mirrorItemsQuery(id, recoveryId, filter === "all" ? undefined : filter));
    const [search, setSearch] = useState("");
    const loaded: readonly Item[] | undefined = query.data?.pages.flatMap(page => page.items);
    const term: string = search.trim().toLowerCase();

    const items: readonly Item[] | undefined = loaded?.filter(item => [
        item.name, item.kind, item.scopePath, item.environment, item.message, item.digest,
    ].join(" ").toLowerCase().includes(term));

    return (
        <Section title="Items">
            <Toolbar label="Filter the recovery items">
                <SearchField label="Search items" value={search} onChange={setSearch} />
                <Select
                    aria-label="Status"
                    className="max-w-40"
                    value={filter}
                    onChange={event => setFilter(event.target.value as Filter)}
                >
                    <option value="all">Every status</option>
                    <option value="planned">Planned</option>
                    <option value="missing">Missing</option>
                    <option value="applied">Applied</option>
                    <option value="skipped">Skipped</option>
                    <option value="failed">Failed</option>
                </Select>
                {query.hasNextPage && loaded !== undefined && (
                    <span className="text-note text-ink-mute">Searches the {loaded.length} loaded items.</span>
                )}
            </Toolbar>
            {query.error !== null && items === undefined && (
                <Failure error={query.error} subject="the recovery items" retry={query.refetch} />
            )}
            {items === undefined && query.error === null && <Pending rows={6} />}
            {loaded?.length === 0 && <p className="py-6 text-ink-soft">No item has this status.</p>}
            {loaded !== undefined && loaded.length > 0 && items?.length === 0 && (
                <p className="py-6 text-ink-soft">No item matches.</p>
            )}
            {items !== undefined && items.length > 0 && (
                <>
                    <Ledger label="Recovery items" columns={["Name", "Kind", "Scope", "Status", "Details"]}>
                        {items.map(item => (
                            <tr key={item.id}>
                                <Cell><span className="font-mono text-code break-all">{item.name}</span></Cell>
                                <Cell label="Kind">{item.kind}</Cell>
                                <Cell label="Scope">
                                    <span className="break-all">
                                        {item.scopePath === "" ? "Workspace" : item.scopePath}
                                    </span>
                                    {item.environment !== undefined && (
                                        <span className="block text-note text-ink-mute">{item.environment}</span>
                                    )}
                                </Cell>
                                <Cell label="Status">
                                    <Status tone={TONES[item.status]}><span className="capitalize">{item.status}</span></Status>
                                    <span className="block text-note text-ink-mute">{item.action}</span>
                                </Cell>
                                <Cell label="Details">
                                    {item.digest !== undefined && (
                                        <span className="flex items-start gap-1">
                                            <span className="font-mono text-note break-all">SHA-256 {item.digest}</span>
                                            <Copy value={item.digest} label={`Copy the digest of ${item.name}`} />
                                        </span>
                                    )}
                                    {item.uses !== undefined && (
                                        <span className="block text-note text-ink-mute">
                                            Needed by {item.uses} {item.uses === 1 ? "entry" : "entries"}
                                        </span>
                                    )}
                                    {item.message !== undefined && <span className="break-words">{item.message}</span>}
                                </Cell>
                            </tr>
                        ))}
                    </Ledger>
                </>
            )}
            <More query={query} label="Load more" />
        </Section>
    );
}
