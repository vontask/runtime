import {useQuery} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useEffect, useRef, useState} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import {isCode, type Schema} from "@/api/client";
import {contentQuery, entryQuery, type ContentSource} from "@/api/queries";
import {usePreference} from "@/app/preference";
import {useWorkspace, type Environment} from "@/app/workspace";
import {AssetSummary} from "@/features/assets/asset-field";
import {useDraft, useEdit} from "@/features/drafts/working-draft";
import {FileCrumbs, focusPlace, listSteps, type CrumbStep} from "@/features/files/file-crumbs";
import {
    keepPlace,
    nameOwner,
    useCleanup,
    useKeep,
    useKept,
    type FileKeep,
    type PlaceStore,
} from "@/features/files/file-keep";
import type {ConversionTarget} from "@/features/secrets/conversion-access";
import {PinDialog} from "@/features/templates/pin-dialog";
import {readPin, removePin, type Pin} from "@/features/templates/template-definition";
import {TemplatePin} from "@/features/templates/upgrade-dialog";
import {Button} from "@/ui/button";
import {CodeView} from "@/ui/code";
import {Copy} from "@/ui/copy";
import {Icon} from "@/ui/icon";
import {Menu} from "@/ui/menu";
import {Empty, Failure, Pending, Refusal} from "@/ui/notice";

import {EntryItems, findHeld, useEntryActions} from "./entry-actions";
import {EntryEditor} from "./entry-editor";
import {parseKey} from "./item-address";
import {ItemBadges} from "./item-badges";
import {identifyNode, VARIABLES, WORKLOAD_NAME} from "./item-nodes";
import {assessItem, describeOrigin, type DeployedFiles, type ItemState} from "./item-state";
import type {Item} from "./items";
import {LayerList} from "./layer-list";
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
    readonly files: DeployedFiles | undefined;
    /** Shown for a file that the configuration does not have. It can begin the file with a text. */
    readonly absence: ((begin: (text: string) => void) => ReactNode) | undefined;
    readonly onClose: () => void;
}

/** An open editor. It is kept under the slot `session`, where a menu can also ask for one. */
export interface EditSession {
    readonly kind: EntryKind;
    readonly environment: Environment | undefined;
}

/** Names the unsaved text of one item, so that it is found again after another file was open. */
export function nameOwned(scopeId: string, environmentId: string | undefined, key: string): string {
    return nameOwner("configuration", scopeId, environmentId, key);
}

/** The path or name in an owner that `nameOwned` built. */
export function nameOwnedItem(owner: string): string {
    const {kind, path} = parseKey(owner.split("\n").at(-1)) ?? {kind: "file", path: owner};

    return kind === "workload" ? WORKLOAD_NAME : path;
}

/** Lists where an item lies, from the top of the configuration. */
function listPlaces({kind, path}: Item): readonly CrumbStep[] {
    const top: CrumbStep = {name: "All files", path: ""};

    switch (kind) {
        case "file":
            return listSteps(top.name, path);
        case "variable":
            return [top, {name: "Variables", path: VARIABLES}];
        case "workload":
            return [top];
    }
}

function nameEntry({kind, path}: Item): string {
    switch (kind) {
        case "workload":
            return WORKLOAD_NAME;
        case "variable":
            return path;
        case "file":
            return path.slice(path.lastIndexOf("/") + 1);
    }
}

export function ItemPane(props: PaneProps): ReactElement {
    const {node, item, layers, effective, files, absence, onClose} = props;
    const {name: root, environment, can} = useWorkspace();
    const {key, kind, path, provenance, file} = item;
    const {id: scopeId} = node.scope;
    const keep: FileKeep = useKeep();
    const owner: string = nameOwned(scopeId, environment?.id, key);
    const wide: boolean = can("config.write", {scopeId});
    const editable: boolean = wide || can("config.write", {scopeId, environmentId: environment?.id});
    const actions = useEntryActions();
    const [viewed, setViewedKey] = useState<string>();
    const [stored, storeExpanded] = usePreference("files.layers");

    const [session, setEditSession] = useKept<EditSession | undefined>(owner, "session", () => {
        const wanted: boolean = editable && kind === "workload" && provenance.length === 0;

        return wanted ? {kind, environment: wide ? undefined : environment} : undefined;
    });

    const closed = useRef(false);

    useCleanup(owner);

    // The editor that had the focus is gone, so the name of the entry takes it back.
    useEffect(() => {
        if (session === undefined && closed.current) {
            closed.current = false;

            focusPlace();
        }
    }, [session]);

    const state: ItemState = assessItem(item, scopeId, files);
    const layer: Layer | undefined = layers.find(candidate => candidate.key === viewed);

    const chosen: Provenance | undefined = provenance
        .find(source => createKey(source.scopeId, source.environmentId) === viewed);

    // What is set for the viewed environment decides over what is set for all of them.
    const specific: Held | undefined = environment === undefined ? undefined : findHeld(item, environment.id);
    const held: Held | undefined = specific ?? findHeld(item, undefined);

    const place: Environment | undefined = held?.environmentId === undefined && wide ? undefined : environment;
    const removed: boolean = held?.change?.delete === true;
    const expanded: boolean = kind !== "file" || stored === "open";

    function finish(): void {
        closed.current = true;

        keep.forget(owner);

        setEditSession(undefined);

        if (provenance.length === 0) {
            onClose();
        }
    }

    function begin(next: EntryKind, target: Environment | undefined): void {
        setEditSession({kind: next, environment: target});
    }

    const entries: ReactNode = editable && (held !== undefined || kind === "file") && (
        <EntryItems item={item} held={held} actions={actions} onEdit={next => begin(next, place)} />
    );

    const crumbs: ReactElement = (
        <FileCrumbs steps={listPlaces(item)} name={nameEntry(item)} place={identifyNode(item)} />
    );

    if (session !== undefined) {
        return (
            <EntryEditor
                node={node}
                item={item}
                owner={owner}
                crumbs={crumbs}
                kind={session.kind}
                environment={session.environment}
                effective={effective}
                onClose={finish}
            />
        );
    }

    if (provenance.length === 0 && !removed) {
        return (
            <article className="min-h-0 flex-1 overflow-y-auto px-4 py-2">
                {crumbs}
                {absence?.(text => {
                    keep.write(owner, "text", text);

                    begin("file", place);
                }) ?? (
                    <Empty
                        title="This isn’t in the configuration"
                        action={editable && (
                            <Button onClick={() => begin(kind, place)}>
                                {kind === "file" ? "Add this file" : "Set it here"}
                            </Button>
                        )}
                    >
                        It may have been removed or renamed since this address was opened.
                    </Empty>
                )}
            </article>
        );
    }

    const details: readonly (string | undefined)[] = file === undefined
        ? []
        : [
            formatBytes(file.size),
            detectFormat(path),
            file.asset === true ? "asset" : undefined,
            file.template ? "variables are filled in" : undefined,
            file.executable ? "executable" : undefined,
        ];

    return (
        <article className="flex min-h-0 flex-1 flex-col">
            <header className="flex min-h-10 flex-wrap items-center gap-x-2 gap-y-1 border-b border-rule px-3 py-1">
                {crumbs}
                {kind !== "workload" && <Copy value={path} label={kind === "file" ? "Copy path" : "Copy name"} />}
                <span className="ml-auto flex items-center gap-1">
                    {editable && held !== undefined && !removed && held.kind !== "exclusion" && (
                        <Button small onClick={() => begin(held.kind, place)}>Edit</Button>
                    )}
                    {editable && held === undefined && kind !== "file" && (
                        <Button small onClick={() => begin(kind, place)}>Set here</Button>
                    )}
                    {entries !== false && (
                        <Menu
                            trigger={held === undefined
                                ? <Button small>Override</Button>
                                : (
                                    <Button
                                        small
                                        tone="quiet"
                                        icon="more"
                                        aria-label={`Actions for ${nameEntry(item)}`}
                                    />
                                )}
                        >
                            {entries}
                        </Menu>
                    )}
                </span>
            </header>
            <div className="flex min-h-7 flex-wrap items-center gap-x-4 border-b border-rule px-3 py-0.5 text-note text-ink-soft">
                {kind === "file"
                    ? (
                        <button
                            type="button"
                            aria-expanded={expanded}
                            onClick={() => storeExpanded(expanded ? undefined : "open")}
                            className="-ml-1 flex min-w-0 items-center gap-1 rounded-xs text-left hover:text-ink"
                        >
                            <Icon name={expanded ? "down" : "right"} size={12} />
                            {describeOrigin(provenance, layers, root)}
                        </button>
                    )
                    : <span>{describeOrigin(provenance, layers, root)}</span>}
                <ItemBadges state={state} />
                <span className="ml-auto text-ink-mute">{details.filter(Boolean).join(", ")}</span>
            </div>
            {expanded && (
                <LayerList
                    item={item}
                    layers={layers}
                    viewed={viewed}
                    actions={actions}
                    onView={setViewedKey}
                    onEdit={(next, {environment: target}) => begin(next, target)}
                />
            )}
            {chosen !== undefined && layer !== undefined && (
                <div className="flex items-center justify-between gap-3 border-b border-rule bg-sunk px-3 py-0.5">
                    <p>Only what <strong className="font-semibold">{nameLayer(layer, root)}</strong> sets</p>
                    <Button small tone="quiet" onClick={() => setViewedKey(undefined)}>Show the result</Button>
                </div>
            )}
            <div className="min-h-0 flex-1">
                {chosen === undefined
                    ? <ResultView node={node} item={item} effective={effective} menu={entries} />
                    : <SourceView item={item} source={chosen} />}
            </div>
            {actions.dialog}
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
    /** What can be done to the item, for the menu of its text. */
    readonly menu: ReactNode;
}

function ResultView({node, item, effective, menu}: ResultProps): ReactElement | null {
    const {kind, path, provenance, file, variable} = item;
    const {draft, changes} = useDraft();
    const keep: FileKeep = useKeep();

    if (effective !== undefined) {
        if (kind === "workload") {
            return <Padded><WorkloadResult node={node} item={item} workload={effective.workload} /></Padded>;
        }

        if (variable !== undefined) {
            return <Padded><VariableValue source={variable.source} conversion={variable.conversion} /></Padded>;
        }

        if (file !== undefined && file.asset !== true) {
            return (
                <ContentView
                    fill
                    position={keepPlace(keep, path)}
                    path={path}
                    menu={menu}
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
        return <Padded><p className="text-ink-mute">Choose a place above to read what it sets.</p></Padded>;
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
        return <Padded><p className="text-ink-soft">{item.path} is left out here, so it isn’t deployed.</p></Padded>;
    }

    if (kind === "file") {
        if (changeId !== undefined && draft !== undefined) {
            return <ContentView fill path={item.path} source={{kind: "change", draftId: draft.id, changeId}} />;
        }

        return entryId === undefined
            ? <Padded><Pending /></Padded>
            : <ContentView fill path={item.path} source={{kind: "entry", entryId}} />;
    }

    return (
        <Padded>
            {payload === undefined ? <InheritedView entryId={entryId} /> : <PayloadView payload={payload} />}
        </Padded>
    );
}

function InheritedView({entryId}: {readonly entryId: string | undefined}): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery({...entryQuery(id, entryId ?? ""), enabled: entryId !== undefined});

    if (error !== null) {
        return <Failure error={error} subject="what is set there" retry={refetch} />;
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

/** The editor reaches the edges of its pane. Everything else keeps a distance from them. */
function Padded({children}: {readonly children: ReactNode}): ReactElement {
    return <div className="h-full overflow-y-auto px-4 py-3">{children}</div>;
}

interface ContentProps {
    readonly path: string;
    readonly source: ContentSource;
    /** Takes the height of the pane that it is in. */
    readonly fill?: boolean;
    readonly position?: PlaceStore;
    /** What can be done to the file, for the menu of its text. */
    readonly menu?: ReactNode;
}

export function ContentView({path, source, fill = false, position, menu}: ContentProps): ReactElement {
    const {id} = useWorkspace();
    const {data, error, refetch} = useQuery(contentQuery(id, source));
    const text: string | undefined = error === null ? data?.text : undefined;

    function explain(): ReactElement {
        if (isCode(error, "content_is_asset")) {
            return <p className="text-ink-soft">An asset. Download it from the Assets page.</p>;
        }

        if (error !== null) {
            return <Failure error={error} subject="this file" retry={refetch} />;
        }

        if (data === undefined) {
            return <Pending rows={5} label="Loading file" />;
        }

        return data.text === undefined
            ? <p className="text-ink-soft">Binary file, {formatBytes(data.bytes.length)}. It cannot be shown as text.</p>
            : <p className="text-ink-mute">Empty file</p>;
    }

    if (text === undefined || text === "") {
        return fill ? <Padded>{explain()}</Padded> : explain();
    }

    return (
        <CodeView
            label={`Contents of ${path}`}
            path={path}
            value={text}
            fill={fill}
            position={position}
            items={menu}
        />
    );
}
