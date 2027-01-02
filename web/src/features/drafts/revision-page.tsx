import {useQuery} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {Schema} from "@/api/client";
import {revisionQuery, writtenQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ContentView, PayloadView} from "@/features/configuration/item-pane";
import {ScopeLink} from "@/features/fleet/scope-link";
import {OriginSection} from "@/features/loop/origin-section";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";

import {RevertDialog} from "./revert-dialog";

type Entry = Schema<"Entry">;

export function RevisionPage(): ReactElement {
    const {id, slug, holds} = useWorkspace();
    const {number: segment = ""} = useParams({strict: false});
    const number: number = Number.parseInt(segment, 10);
    const {data, error, refetch} = useQuery({...revisionQuery(id, number), enabled: number > 0});
    const written = useQuery({...writtenQuery(id, number), enabled: number > 0});
    const [reverting, setRevertOpen] = useState(false);

    if (error !== null) {
        return <div className="px-4 pt-4 sm:px-6"><Failure error={error} subject="this revision" retry={refetch} /></div>;
    }

    if (data === undefined) {
        return <div className="px-4 pt-4 sm:px-6"><Pending /></div>;
    }

    const entries: readonly Entry[] = written.data ?? [];

    return (
        <Page
            title={`Revision ${data.number}`}
            crumbs={[
                <Link
                    key="published"
                    to="/$workspace/changes"
                    params={{workspace: slug}}
                    search={previous => ({env: previous.env, show: "published"})}
                    className="hover:text-ink hover:underline"
                >
                    Published
                </Link>,
            ]}
            summary={(
                <>
                    <span className="block whitespace-pre-wrap text-ink">{data.message}</span>
                    <span className="mt-1 block">Published <Moment at={data.createdAt} /> by {data.author.name}</span>
                </>
            )}
            actions={holds("config.write") && (
                <Button icon="revert" onClick={() => setRevertOpen(true)}>Revert</Button>
            )}
        >
            {data.move === undefined
                ? (
                    <Section
                        title="Changes"
                        note="What this revision wrote into the configuration. Each application uses it from its
                            next deployment."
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
            {reverting && (
                <RevertDialog number={number} moved={data.move !== undefined} onClose={() => setRevertOpen(false)} />
            )}
        </Page>
    );
}

function MoveRecord({move}: {readonly move: Schema<"RevisionMove">}): ReactElement {
    const {scopeId, formerParentId, parentId} = move;

    return (
        <Section
            title="Move"
            note="This revision moved an application or group. Reverting does not move it back; to do that, move
                it again."
        >
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 gap-y-1.5 border-t border-edge pt-3">
                <dt className="text-ink-mute">Moved</dt>
                <dd><ScopeLink scopeId={scopeId} /></dd>
                <dt className="text-ink-mute">From</dt>
                <dd><ScopeLink scopeId={formerParentId ?? ""} /></dd>
                <dt className="text-ink-mute">To</dt>
                <dd><ScopeLink scopeId={parentId ?? ""} /></dd>
            </dl>
        </Section>
    );
}

const KINDS: Readonly<Partial<Record<Entry["kind"], string>>> = {patch: "override", workload: "settings"};

function describeKind(kind: Entry["kind"]): string {
    return KINDS[kind] ?? kind;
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
            <div className="flex min-h-9 flex-wrap items-center gap-x-3 py-1">
                <Button
                    small
                    tone="quiet"
                    icon={open ? "down" : "right"}
                    disabled={!expandable}
                    aria-expanded={open}
                    aria-label={`Show ${path}`}
                    onClick={() => setExpansion(!open)}
                />
                <span className={`font-medium break-all ${deleted ? "line-through" : ""}`}>
                    {kind === "workload" ? "Container and resources" : path}
                </span>
                <span className="text-ink-soft">
                    {deleted ? "removed" : kind === "exclusion" ? "excluded" : describeKind(kind)} in{" "}
                    <ScopeLink scopeId={scopeId} />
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
