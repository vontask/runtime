import {useQuery} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useRef, useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {isCode, type Schema} from "@/api/client";
import {contentQuery, entryQuery, type ContentSource} from "@/api/queries";
import {useWorkspace, type Environment} from "@/app/workspace";
import {AssetSummary} from "@/features/assets/asset-field";
import {useDraft, useEdit, useRemoval, useUndo} from "@/features/drafts/working-draft";
import {PinDialog} from "@/features/templates/pin-dialog";
import {readPin, removePin, type Pin} from "@/features/templates/template-definition";
import {TemplatePin} from "@/features/templates/upgrade-dialog";
import {choosePermission, readTarget, type Conversion, type ConversionTarget} from "@/features/secrets/conversion-access";
import {ConversionDialog} from "@/features/secrets/conversion-dialog";
import {Button} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Copy} from "@/ui/copy";
import {Icon} from "@/ui/icon";
import {Item as MenuItem, Menu} from "@/ui/menu";
import {Failure, Pending, Refusal} from "@/ui/notice";

import {EntryEditor} from "./entry-editor";
import type {Item} from "./items";
import {
    createKey,
    detectFormat,
    formatBytes,
    listLayers,
    nameLayer,
    type EntryKind,
    type Held,
    type Layer,
    type Provenance,
} from "./layers";
import {PatchList} from "./patch-list";
import {useInheritance} from "./workload-inheritance";
import {resolveWorkload, type Contribution} from "./workload-layers";
import {WorkloadSummary} from "./workload-summary";

interface PaneProps {
    readonly node: ScopeNode;
    readonly item: Item;
    readonly layers: readonly Layer[];
    readonly effective: Schema<"Effective"> | undefined;
    /** Opens this editor immediately for an item that was just named. */
    readonly fresh: EntryKind | undefined;
    readonly onClose: () => void;
}

interface Session {
    readonly kind: EntryKind;
    readonly environment: Environment | undefined;
}

function describeRole(kind: EntryKind, first: boolean): string {
    switch (kind) {
        case "file":
            return first ? "Provides the file" : "Replaces the file";
        case "asset":
            return first ? "Provides the asset" : "Replaces it with an asset";
        case "patch":
            return "Patches values";
        case "exclusion":
            return "Removes the file";
        case "variable":
            return "Sets the value";
        case "workload":
            return first ? "Describes how it runs" : "Changes how it runs";
    }
}

interface LayerProps {
    readonly layer: Layer;
    readonly source: Provenance | undefined;
    readonly first: boolean;
    readonly winner: boolean;
    readonly viewed: boolean;
    readonly held: Held | undefined;
    readonly item: Item;
    readonly onView: () => void;
    readonly onEdit: (kind: EntryKind) => void;
}

function LayerRow(props: LayerProps): ReactElement {
    const {layer, source, first, winner, viewed, held, item, onView, onEdit} = props;
    const {name: root, can} = useWorkspace();
    const {node, environment, here} = layer;
    const removal = useRemoval();
    const undo = useUndo();
    const [conversion, setCurrentConversion] = useState<Conversion>();
    const editable: boolean = here && can("config.write", {scopeId: node.scope.id, environmentId: environment?.id});
    const change = held?.change;
    const removed: boolean = change?.delete === true;
    const entry: Schema<"Entry"> | undefined = change === undefined ? held?.entry : undefined;
    const target: ConversionTarget | undefined = entry === undefined ? undefined : readTarget(entry);

    const convertible: boolean = target !== undefined
        && can(choosePermission(target), {scopeId: node.scope.id, environmentId: environment?.id});

    const solid: string = here ? "bg-here" : winner ? "bg-ink" : "bg-ink-mute";

    const patchable: boolean = item.kind === "file"
        && item.file?.asset !== true
        && detectFormat(item.path) !== undefined;

    return (
        <li className={`relative flex min-h-9 flex-wrap items-center gap-x-3 pr-1 ${viewed ? "bg-hover" : ""}`}>
            <span
                aria-hidden="true"
                className={`h-2 w-12 shrink-0 ${environment === undefined ? "mr-3" : "ml-3"} ${source === undefined ? "bg-rule" : solid}`}
            />
            <span className="min-w-0 flex-1 py-1">
                {source === undefined
                    ? <span className="text-ink-mute">{nameLayer(layer, root)}</span>
                    : (
                        <button
                            type="button"
                            aria-pressed={viewed}
                            onClick={onView}
                            className="text-left decoration-edge underline-offset-3 hover:underline"
                        >
                            <span className="font-medium">{nameLayer(layer, root)}</span>
                            <span className="ml-2 text-ink-soft">{describeRole(source.kind, first)}</span>
                        </button>
                    )}
                {removed && <span className="ml-2 text-here">Removal drafted</span>}
                {!removed && change !== undefined && <span className="ml-2 text-here">Drafted</span>}
            </span>
            {source?.mandatory === true && (
                <span className="flex items-center gap-1 text-note text-ink-soft"><Icon name="lock" size={14} />Mandatory</span>
            )}
            {source?.revision !== undefined && change === undefined && (
                <span className="font-mono text-note text-ink-mute">r{source.revision}</span>
            )}
            {editable && (
                <span className="flex items-center">
                    {held !== undefined && !removed && held.kind !== "exclusion" && (
                        <Button small tone="quiet" onClick={() => onEdit(held.kind)}>Edit</Button>
                    )}
                    {held === undefined && item.kind !== "file" && (
                        <Button small tone="quiet" onClick={() => onEdit(item.kind)}>Set here</Button>
                    )}
                    {(held !== undefined || item.kind === "file") && (
                        <Menu
                            trigger={held === undefined
                                ? <Button small tone="quiet">Override</Button>
                                : (
                                    <Button
                                        small
                                        tone="quiet"
                                        icon="more"
                                        aria-label={`Actions for ${nameLayer(layer, root)}`}
                                    />
                                )}
                        >
                            {patchable && held?.kind !== "patch" && (
                                <MenuItem icon="patch" note="Change some values" onSelect={() => onEdit("patch")}>
                                    Patch
                                </MenuItem>
                            )}
                            {item.kind === "file" && held?.kind !== "file" && (
                                <MenuItem icon="file" note="Ignore the layers below" onSelect={() => onEdit("file")}>
                                    Replace file
                                </MenuItem>
                            )}
                            {item.kind === "file" && held?.kind !== "asset" && (
                                <MenuItem icon="asset" note="Use an uploaded file" onSelect={() => onEdit("asset")}>
                                    Replace with an asset
                                </MenuItem>
                            )}
                            {item.kind === "file" && held?.kind !== "exclusion" && (
                                <MenuItem
                                    icon="exclusion"
                                    note="Leave it out here"
                                    onSelect={() => onEdit("exclusion")}
                                >
                                    Exclude
                                </MenuItem>
                            )}
                            {convertible && entry !== undefined && target !== undefined && (
                                <MenuItem
                                    icon={target === "secret" ? "lock" : "reveal"}
                                    note={target === "secret" ? "Encrypt the value" : "Make the value readable"}
                                    onSelect={() => setCurrentConversion({target, entries: [entry.id]})}
                                >
                                    {target === "secret" ? "Turn into a secret" : "Turn into plaintext"}
                                </MenuItem>
                            )}
                            {change !== undefined && (
                                <MenuItem icon="revert" onSelect={() => undo.mutate(change)}>
                                    Drop drafted change
                                </MenuItem>
                            )}
                            {held?.entry !== undefined && !removed && (
                                <MenuItem icon="remove" danger onSelect={() => removal.mutate(held)}>
                                    Remove from this layer
                                </MenuItem>
                            )}
                        </Menu>
                    )}
                </span>
            )}
            {conversion !== undefined && (
                <ConversionDialog {...conversion} onClose={() => setCurrentConversion(undefined)} />
            )}
        </li>
    );
}

export function ItemPane({node, item, layers, effective, fresh, onClose}: PaneProps): ReactElement {
    const {name: root, environment, can} = useWorkspace();
    const {kind, path, provenance, held, file} = item;
    const writable: boolean = can("config.write", {scopeId: node.scope.id});
    const [viewed, setViewedKey] = useState<string>();

    const [session, setEditSession] = useState<Session | undefined>(() => {
        const wanted: boolean = fresh !== undefined || (kind === "workload" && provenance.length === 0);

        return wanted ? {kind: fresh ?? kind, environment: writable ? undefined : environment} : undefined;
    });

    const edited = useRef(false);

    /** Takes focus back when the editor closes, or when choosing the item hid the list that had it. */
    function claimFocus(heading: HTMLHeadingElement | null): void {
        if (heading !== null && (edited.current || document.activeElement?.checkVisibility() === false)) {
            edited.current = false;

            heading.focus();
        }
    }

    const sources = new Map(provenance.map(source => [createKey(source.scopeId, source.environmentId), source]));
    const [base] = provenance;
    const winner: Provenance | undefined = provenance.at(-1);
    const chosen: Provenance | undefined = viewed === undefined ? undefined : sources.get(viewed);
    const layer: Layer | undefined = layers.find(candidate => candidate.key === viewed);
    const relevant: readonly Layer[] = layers.filter(candidate => candidate.here || sources.has(candidate.key));
    const silent: readonly Layer[] = layers.filter(candidate => !relevant.includes(candidate));

    function findHeld(environmentId: string | undefined): Held | undefined {
        const rivals: readonly Held[] = held.filter(entry => entry.environmentId === environmentId);

        // Changing kind drafts a deletion beside the new entry. The new entry is the one worth showing.
        return rivals.find(entry => entry.change?.delete !== true) ?? rivals[0];
    }

    if (session !== undefined) {
        return (
            <EntryEditor
                node={node}
                item={item}
                kind={session.kind}
                environment={session.environment}
                effective={effective}
                onClose={() => {
                    edited.current = true;

                    setEditSession(undefined);

                    if (provenance.length === 0) {
                        onClose();
                    }
                }}
            />
        );
    }

    return (
        <article className="px-4 pt-3 pb-16 sm:px-8">
            <Button small tone="quiet" icon="left" className="mb-2 -ml-2 lg:hidden" onClick={onClose}>All items</Button>
            <header className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <h2
                    ref={claimFocus}
                    tabIndex={-1}
                    className={kind === "workload" ? "text-lead font-semibold" : "font-mono text-base font-semibold break-all"}
                >
                    {kind === "workload" ? "How it runs" : path}
                </h2>
                {kind !== "workload" && <Copy value={path} label={kind === "file" ? "Copy path" : "Copy name"} />}
                {file !== undefined && (
                    <span className="text-note text-ink-mute">
                        {[
                            formatBytes(file.size),
                            detectFormat(path),
                            file.asset ? "asset" : undefined,
                            file.template ? "template" : undefined,
                            file.executable ? "executable" : undefined,
                        ].filter(Boolean).join(", ")}
                    </span>
                )}
            </header>
            <section aria-label="Layers" className="mt-3 border-y border-rule py-1.5">
                <ol>
                    {relevant.toReversed().map(candidate => {
                        const source: Provenance | undefined = sources.get(candidate.key);

                        return (
                            <LayerRow
                                key={candidate.key}
                                layer={candidate}
                                source={source}
                                first={source === base}
                                winner={source === winner}
                                viewed={candidate.key === viewed}
                                held={candidate.here ? findHeld(candidate.environment?.id) : undefined}
                                item={item}
                                onView={() => setViewedKey(viewed === candidate.key ? undefined : candidate.key)}
                                onEdit={next => setEditSession({kind: next, environment: candidate.environment})}
                            />
                        );
                    })}
                </ol>
                {silent.length > 0 && (
                    <p className="py-1.5 pl-18 text-note text-ink-mute">
                        Not set by {silent.toReversed().map(candidate => nameLayer(candidate, root)).join(", ")}
                    </p>
                )}
            </section>
            <div className="mt-4">
                {chosen !== undefined && layer !== undefined && (
                    <div className="mb-2 flex items-center justify-between gap-3">
                        <p>Only what <strong className="font-semibold">{nameLayer(layer, root)}</strong> contributes</p>
                        <Button small tone="quiet" onClick={() => setViewedKey(undefined)}>Show the result</Button>
                    </div>
                )}
                {chosen === undefined
                    ? <ResultView node={node} item={item} effective={effective} />
                    : <SourceView item={item} source={chosen} />}
            </div>
        </article>
    );
}

interface WorkloadProps {
    readonly node: ScopeNode;
    readonly item: Item;
    readonly workload: Schema<"WorkloadDocument">;
}

/** The result is known without its origins, so those are added once they arrive. */
function WorkloadResult({node, item, workload}: WorkloadProps): ReactElement {
    const {environment, can, slug} = useWorkspace();
    const navigate = useNavigate();
    const edit = useEdit();
    const [pinning, setPinning] = useState(false);
    const {contributions = []} = useInheritance(node, environment);
    const pin: Pin | undefined = readPin(resolveWorkload(contributions));
    const holder: Contribution | undefined = contributions.findLast(entry => entry.workload["template"] !== undefined);
    const layer: Layer | undefined = listLayers(node, environment).find(({key}) => key === holder?.key);

    const inheritedPlace = layer === undefined
        ? undefined
        : {scopeId: layer.node.scope.id, environmentId: layer.environment?.id};

    const place = node.scope.kind === "application"
        ? {scopeId: node.scope.id, environmentId: environment?.id}
        : inheritedPlace;

    const editable: boolean = can("config.write", {scopeId: node.scope.id, environmentId: environment?.id});
    const subject: string = node.scope.kind === "root" ? "the workspace" : node.scope.name;

    function remove(): void {
        const held = item.held.find(entry => entry.kind === "workload"
            && entry.environmentId === environment?.id);

        const source = held?.change ?? held?.entry;
        const nextWorkload = removePin(held?.change?.workload);

        edit.mutate({
            title: `Remove template from ${subject}`,
            change: {
                scopeId: node.scope.id,
                ...(environment === undefined ? {} : {environmentId: environment.id}),
                kind: "workload",
                path: "workload",
                mandatory: source?.mandatory ?? false,
                ...(source?.include !== undefined && source.include.length > 0 ? {include: source.include} : {}),
                ...(source?.exclude !== undefined && source.exclude.length > 0 ? {exclude: source.exclude} : {}),
                workload: nextWorkload,
            },
        }, {
            onSuccess: ({draftId}) => {
                void navigate({
                    to: "/$workspace/drafts/$draftId",
                    params: {workspace: slug, draftId},
                    search: previous => ({env: previous.env}),
                });
            },
        });
    }

    if (pin !== undefined) {
        return (
            <WorkloadSummary
                workload={workload}
                contributions={contributions}
                template={(
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                        <TemplatePin pin={pin} place={place} />
                        {editable && node.scope.kind === "application" && (
                            <Button small tone="quiet" busy={edit.isPending} onClick={remove}>
                                Remove template
                            </Button>
                        )}
                        {edit.error !== null && <Refusal error={edit.error} />}
                    </div>
                )}
            />
        );
    }

    const chooser: ReactElement = (
        <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
            <span className="text-ink-mute">No template</span>
            {editable && (
                <Button small onClick={() => setPinning(true)}>Use a template</Button>
            )}
            {pinning && (
                <PinDialog
                    node={node}
                    environmentId={environment?.id}
                    onClose={() => setPinning(false)}
                />
            )}
        </span>
    );

    return (
        <WorkloadSummary
            workload={workload}
            contributions={contributions}
            template={node.scope.kind === "application" ? chooser : undefined}
        />
    );
}

interface ResultProps {
    readonly node: ScopeNode;
    readonly item: Item;
    readonly effective: Schema<"Effective"> | undefined;
}

function ResultView({node, item, effective}: ResultProps): ReactElement | null {
    const {kind, path, provenance, file, variable} = item;
    const {draft, changes} = useDraft();

    if (effective !== undefined) {
        if (kind === "workload") {
            return <WorkloadResult node={node} item={item} workload={effective.workload} />;
        }

        if (variable !== undefined) {
            return <VariableValue source={variable.source} conversion={variable.conversion} />;
        }

        if (file !== undefined && file.asset !== true) {
            return (
                <ContentView
                    path={path}
                    source={{
                        kind: "effective",
                        path,
                        scopeId: effective.applicationId,
                        environmentId: effective.environmentId,
                        ...(draft !== undefined && changes.length > 0 ? {draftId: draft.id} : {}),
                    }}
                />
            );
        }
    }

    const last: Provenance | undefined = provenance.at(-1);

    if (last === undefined) {
        return null;
    }

    if (provenance.length > 1 && file?.asset !== true) {
        return <p className="text-ink-mute">Select a layer to read what it sets.</p>;
    }

    return <SourceView item={item} source={last} />;
}

interface SourceProps {
    readonly item: Item;
    readonly source: Provenance;
}

/** What one layer contributes on its own. */
function SourceView({item, source}: SourceProps): ReactElement {
    const {draft, changes} = useDraft();
    const {entryId, changeId, kind, scopeId, environmentId} = source;

    const held: Held | undefined = item.held.find(entry => entry.scopeId === scopeId
        && entry.environmentId === environmentId);

    const payload = held?.change ?? held?.entry ?? changes.find(change => change.id === changeId);

    if (kind === "exclusion") {
        return <p className="text-ink-soft">This layer leaves {item.path} out.</p>;
    }

    if (kind === "file") {
        if (changeId !== undefined && draft !== undefined) {
            return <ContentView path={item.path} source={{kind: "change", draftId: draft.id, changeId}} />;
        }

        return entryId === undefined ? <Pending /> : <ContentView path={item.path} source={{kind: "entry", entryId}} />;
    }

    return payload === undefined
        ? <InheritedView entryId={entryId} />
        : <PayloadView payload={payload} />;
}

function InheritedView({entryId}: {readonly entryId: string | undefined}): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery({...entryQuery(id, entryId ?? ""), enabled: entryId !== undefined});

    if (error !== null) {
        return <Failure error={error} subject="this layer" retry={refetch} />;
    }

    return data === undefined ? <Pending /> : <PayloadView payload={data} />;
}

type Payload = Pick<Schema<"Entry">, "asset" | "patch" | "variable" | "workload">
    & Pick<Schema<"Change">, "conversion">;

export function PayloadView({payload}: {readonly payload: Payload}): ReactElement | null {
    if (payload.asset !== undefined) {
        return <AssetSummary reference={payload.asset} />;
    }

    if (payload.patch !== undefined) {
        return <PatchList operations={payload.patch.operations} />;
    }

    if (payload.variable !== undefined || payload.conversion !== undefined) {
        return <VariableValue source={payload.variable ?? {}} conversion={payload.conversion} />;
    }

    if (payload.workload !== undefined) {
        return (
            <CodeView label="Workload layer" path="workload.json" value={JSON.stringify(payload.workload, null, 2)} />
        );
    }

    return null;
}

interface ValueProps {
    readonly source: Schema<"VariableSource">;
    /** What publication makes of the variable. Until then its value stays out of the draft. */
    readonly conversion?: ConversionTarget | undefined;
}

export function VariableValue({source, conversion}: ValueProps): ReactElement {
    if (conversion === "secret") {
        return (
            <p className="flex items-center gap-2">
                <Icon name="secret" className="text-ink-mute" />
                A secret that takes over the current value when this is published
            </p>
        );
    }

    if (conversion === "plaintext") {
        return (
            <div className="grid gap-1.5">
                <VariableValue source={source} />
                <p className="flex gap-2 text-warn">
                    <Icon name="warning" className="mt-[3px]" />
                    Publishing this makes the value readable plaintext and keeps it in the history permanently.
                </p>
            </div>
        );
    }

    if (source.secret !== undefined) {
        return (
            <p className="flex items-center gap-2">
                <Icon name="secret" className="text-ink-mute" />
                <span>
                    Secret <strong className="font-semibold">{source.secret.name ?? "without a visible name"}</strong>,{" "}
                    {source.secret.version === undefined
                        ? "latest version at release"
                        : `version ${source.secret.version}`}
                </span>
            </p>
        );
    }

    return source.literal === ""
        ? <p className="text-ink-mute">Empty text</p>
        : <pre className="rounded-sm bg-sunk px-3 py-2 font-mono text-code break-all whitespace-pre-wrap">{source.literal}</pre>;
}

interface ContentProps {
    readonly path: string;
    readonly source: ContentSource;
}

export function ContentView({path, source}: ContentProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(contentQuery(id, source));

    if (isCode(error, "content_is_asset")) {
        return <p className="text-ink-soft">An asset. Download it from the Assets page.</p>;
    }

    if (error !== null) {
        return <Failure error={error} subject="this file" retry={refetch} />;
    }

    if (data === undefined) {
        return <Pending rows={5} label="Loading file" />;
    }

    if (data.text === undefined) {
        return <p className="text-ink-soft">Binary file, {formatBytes(data.bytes.length)}. It cannot be shown as text.</p>;
    }

    return data.text === ""
        ? <p className="text-ink-mute">Empty file</p>
        : <CodeView label={`Contents of ${path}`} path={path} value={data.text} />;
}
