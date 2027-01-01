import {useQuery} from "@tanstack/react-query";
import {useNavigate, useSearch} from "@tanstack/react-router";
import {useMemo, useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import {ApiError, isCode, type Schema} from "@/api/client";
import {effectiveQuery, entriesQuery} from "@/api/queries";
import {useEnvironment, useWorkspace} from "@/app/workspace";
import {useDraft} from "@/features/drafts/working-draft";
import {ReachNote} from "@/features/groups/reach-note";
import {EXPOSURE_PERMISSION, PROTECTION_PERMISSION, type Conversion} from "@/features/secrets/conversion-access";
import {ConversionDialog} from "@/features/secrets/conversion-dialog";
import {readViolations, type Violation} from "@/features/templates/template-definition";
import {Button} from "@/ui/button";
import {Icon} from "@/ui/icon";
import {Item as MenuItem, Menu} from "@/ui/menu";
import {Callout, Empty, Failure, Pending} from "@/ui/notice";
import {Strata} from "@/ui/strata";

import {AddDialog} from "./add-dialog";
import {ItemPane} from "./item-pane";
import {buildItems, type Item} from "./items";
import {drawStrata, listLayers, mergeHeld, type EntryKind, type ItemKind, type Layer} from "./layers";
import {VariableChooser} from "./variable-chooser";
import {ViolationList} from "./violation-list";

interface RowProps {
    readonly item: Item;
    readonly layers: readonly Layer[];
    readonly selected: boolean;
    /** The reader has just come back from this item, so it takes focus. */
    readonly returned: boolean;
    readonly onSelect: () => void;
}

function focusRow(row: HTMLButtonElement | null): void {
    row?.focus();
}

function ItemRow({item, layers, selected, returned, onSelect}: RowProps): ReactElement {
    const {name: root} = useWorkspace();
    const {kind, path, provenance, held} = item;
    const drafted: boolean = held.some(entry => entry.change !== undefined);
    const excluded: boolean = provenance.at(-1)?.kind === "exclusion";
    const slash: number = path.lastIndexOf("/") + 1;

    return (
        <button
            ref={returned ? focusRow : undefined}
            type="button"
            aria-current={selected ? "true" : undefined}
            onClick={onSelect}
            className={`relative flex min-h-9 w-full items-center gap-3 border-b border-rule py-1.5 pr-3 pl-4 text-left -outline-offset-2 sm:pl-8 lg:pl-8 pointer-coarse:min-h-11 ${selected ? "bg-hover" : "hover:bg-sunk"}`}
        >
            {selected && <span aria-hidden="true" className="absolute inset-y-0 left-0 w-[3px] bg-here" />}
            <Strata layers={drawStrata(layers, provenance, root)} />
            <span className={`min-w-0 flex-1 text-code break-words ${excluded ? "text-ink-mute line-through" : ""} ${kind === "workload" ? "font-sans text-base" : "font-mono"}`}>
                {kind === "workload"
                    ? "How it runs"
                    : <><span className="text-ink-mute">{path.slice(0, slash)}</span>{path.slice(slash)}</>}
            </span>
            {excluded && <span className="text-note text-ink-mute">Excluded</span>}
            {provenance.some(source => source.mandatory) && (
                <span title="Mandatory"><Icon name="lock" size={14} className="text-ink-mute" /></span>
            )}
            {drafted && <span className="text-note text-here">Drafted</span>}
        </button>
    );
}

interface GroupProps {
    readonly title: string;
    readonly items: readonly Item[];
    readonly layers: readonly Layer[];
    readonly selected: string | undefined;
    readonly returned: string | undefined;
    readonly action?: ReactElement | false;
    readonly onSelect: (key: string) => void;
}

function ItemGroup(props: GroupProps): ReactElement | null {
    const {title, items, layers, selected, returned, action, onSelect} = props;

    if (items.length === 0) {
        return null;
    }

    return (
        <section aria-label={title}>
            <div className="flex items-end justify-between gap-3 border-b border-edge px-4 pt-4 pb-1.5 sm:pl-8">
                <h2 className="text-note font-medium text-ink-mute">
                    {title} <span className="ml-1">{items.length}</span>
                </h2>
                {action}
            </div>
            {items.map(item => (
                <ItemRow
                    key={item.key}
                    item={item}
                    layers={layers}
                    selected={item.key === selected}
                    returned={item.key === returned}
                    onSelect={() => onSelect(item.key)}
                />
            ))}
        </section>
    );
}

function parseKey(key: string | undefined): {readonly kind: ItemKind; readonly path: string} | undefined {
    const [, kind, path] = /^(file|variable|workload):(.+)$/s.exec(key ?? "") ?? [];

    return kind === undefined || path === undefined ? undefined : {kind: kind as ItemKind, path};
}

interface Fresh {
    readonly key: string;
    readonly kind: EntryKind;
}

export function ConfigurationView({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, environments, environment, can, name: root} = useWorkspace();
    const {scope} = node;
    const {draft, changes} = useDraft();
    const selectEnvironment = useEnvironment();
    const navigate = useNavigate();
    const selected: string | undefined = useSearch({strict: false, select: search => search.item});
    const [adding, setAddKind] = useState<"file" | "asset" | "variable">();
    const [filter, setFilterText] = useState("");
    const [fresh, setFreshItem] = useState<Fresh>();
    const [left, setLeftKey] = useState<string>();
    const [choosing, setChooserOpen] = useState(false);
    const [conversion, setCurrentConversion] = useState<Conversion>();
    const resolvable: boolean = scope.kind === "application" && environment !== undefined;
    const drafted: boolean = draft !== undefined && changes.length > 0;
    const entries = useQuery(entriesQuery(id, scope.id));

    const effective = useQuery({
        ...effectiveQuery(id, {
            scopeId: scope.id,
            environmentId: environment?.id ?? "",
            draftId: drafted ? draft?.id : undefined,
        }),
        enabled: resolvable,
    });

    // A result from before the edit that broke the configuration would hide the mistake.
    const resolved: Schema<"Effective"> | undefined = resolvable && effective.error === null
        ? effective.data
        : undefined;

    const violations: readonly Violation[] = effective.error instanceof ApiError
        ? readViolations(effective.error.details)
        : [];

    const layers: readonly Layer[] = useMemo(() => {
        if (resolvable) {
            return listLayers(node, environment);
        }

        const [general] = listLayers(node, undefined).slice(-1);
        const varied: readonly Schema<"Environment">[] = environment === undefined ? environments : [environment];

        return general === undefined
            ? []
            : [general, ...varied.map(item => ({...general, key: `${scope.id}/${item.id}`, environment: item}))];
    }, [resolvable, node, environment, environments, scope.id]);

    const items: readonly Item[] = useMemo(() => {
        const held = mergeHeld(scope.id, entries.data ?? [], changes).filter(entry => environment === undefined
            || entry.environmentId === undefined
            || entry.environmentId === environment.id);

        return buildItems(held, resolved);
    }, [scope.id, entries.data, changes, environment, resolved]);

    const editable: boolean = can("config.write", {scopeId: scope.id, environmentId: environment?.id});

    const place = {scopeId: scope.id, environmentId: environment?.id};

    const convertible: boolean = editable
        && (can(PROTECTION_PERMISSION, place) || can(EXPOSURE_PERMISSION, place))
        && items.some(({kind, held}) => kind === "variable" && held.some(({entry}) => entry !== undefined));

    function select(key: string | undefined): void {
        void navigate({to: ".", search: previous => ({...previous, item: key})});
    }

    if (entries.isPending || (resolvable && effective.isPending)) {
        return <div className="px-4 sm:px-8"><Pending rows={8} label="Loading configuration" /></div>;
    }

    if (entries.error !== null) {
        return (
            <div className="px-4 sm:px-8">
                <Failure error={entries.error} subject="this configuration" retry={entries.refetch} />
            </div>
        );
    }

    const terms: string = filter.trim().toLowerCase();
    const shown: readonly Item[] = items.filter(item => item.path.toLowerCase().includes(terms));
    const target = parseKey(selected);

    const current: Item | undefined = items.find(item => item.key === selected)
        ?? (target === undefined || selected === undefined
            ? undefined
            : {key: selected, ...target, provenance: [], held: [], file: undefined, variable: undefined});

    const subject: string = scope.kind === "root" ? root : scope.name;

    return (
        <>
            <div className="grid gap-2 px-4 py-3 empty:hidden sm:px-8">
                <ReachNote node={node} />
                {scope.kind === "application" && environment === undefined && environments.length > 0 && (
                    <Callout>
                        Showing only what {subject} sets itself. Choose an environment to include what it inherits:{" "}
                        {environments.slice(0, 4).map(item => (
                            <button
                                key={item.id}
                                type="button"
                                onClick={() => selectEnvironment(item)}
                                className="mr-3 font-medium text-ink underline decoration-edge underline-offset-3 hover:decoration-ink"
                            >
                                {item.name}
                            </button>
                        ))}
                    </Callout>
                )}
                {resolvable && effective.error !== null && !isCode(effective.error, "not_found") && (
                    <Callout tone="warning">
                        <p className="font-semibold">This configuration does not resolve</p>
                        {violations.length === 0
                            ? <p>{effective.error.message}</p>
                            : <ViolationList violations={violations} />}
                        <p className="mt-1">Only what {subject} sets itself is shown until this is corrected.</p>
                    </Callout>
                )}
            </div>
            <div className="grid lg:min-h-[calc(100dvh-13rem)] lg:grid-cols-[minmax(17rem,24rem)_minmax(0,1fr)]">
                <div className={`border-rule lg:block lg:border-r ${current === undefined ? "" : "hidden"}`}>
                    <div className="flex gap-2 px-4 pt-3 sm:pl-8">
                        <label className="flex h-8 min-w-0 flex-1 items-center gap-2 rounded-sm bg-sunk px-2 inset-ring inset-ring-rule focus-within:inset-ring-2 focus-within:inset-ring-here pointer-coarse:h-10">
                            <Icon name="search" className="text-ink-mute" />
                            <span className="sr-only">Filter by path or name</span>
                            <input
                                type="search"
                                value={filter}
                                placeholder="Filter"
                                onChange={event => setFilterText(event.target.value)}
                                className="min-w-0 flex-1 bg-transparent outline-none placeholder:text-ink-mute"
                            />
                        </label>
                        {editable && (
                            <Menu trigger={<Button icon="add">Add</Button>}>
                                <MenuItem icon="file" onSelect={() => setAddKind("file")}>File</MenuItem>
                                <MenuItem icon="asset" onSelect={() => setAddKind("asset")}>Asset</MenuItem>
                                <MenuItem icon="variable" onSelect={() => setAddKind("variable")}>Variable</MenuItem>
                                <MenuItem icon="workload" onSelect={() => select("workload:workload")}>
                                    How it runs
                                </MenuItem>
                            </Menu>
                        )}
                    </div>
                    {([
                        ["workload", "Workload"],
                        ["file", "Files"],
                        ["variable", "Variables"],
                    ] as const).filter(([kind]) => kind !== "variable" || !choosing).map(([kind, title]) => (
                        <ItemGroup
                            key={kind}
                            title={title}
                            items={shown.filter(item => item.kind === kind)}
                            layers={layers}
                            selected={selected}
                            returned={current === undefined ? left : undefined}
                            action={kind === "variable" && convertible && (
                                <Button small tone="quiet" className="-my-1.5" onClick={() => setChooserOpen(true)}>
                                    Convert
                                </Button>
                            )}
                            onSelect={key => {
                                setLeftKey(undefined);

                                select(key);
                            }}
                        />
                    ))}
                    {choosing && (
                        <VariableChooser
                            items={shown.filter(item => item.kind === "variable")}
                            onConvert={(target, chosen) => setCurrentConversion({target, entries: chosen})}
                            onClose={() => setChooserOpen(false)}
                        />
                    )}
                    {items.length === 0 && (
                        <div className="px-4 sm:pl-8">
                            <Empty title={`Nothing is set on ${subject}`}>
                                {scope.kind === "application"
                                    ? "Add how it runs, its files, and its variables. Shared values belong on a group."
                                    : `Anything added here applies to every application that lives in ${subject}.`}
                            </Empty>
                        </div>
                    )}
                    {items.length > 0 && shown.length === 0 && (
                        <p className="px-4 py-4 text-ink-mute sm:pl-8">No match for “{filter.trim()}”.</p>
                    )}
                </div>
                <div className={`min-w-0 ${current === undefined ? "hidden lg:block" : ""}`}>
                    {current === undefined
                        ? <Guide resolvable={resolvable} layers={layers} subject={subject} />
                        : (
                            <ItemPane
                                key={`${current.key}/${environment?.id ?? ""}`}
                                node={node}
                                item={current}
                                layers={layers}
                                effective={resolved}
                                fresh={fresh?.key === current.key ? fresh.kind : undefined}
                                onClose={() => {
                                    setLeftKey(selected);

                                    select(undefined);
                                }}
                            />
                        )}
                </div>
            </div>
            {conversion !== undefined && (
                <ConversionDialog
                    {...conversion}
                    onDone={() => setChooserOpen(false)}
                    onClose={() => setCurrentConversion(undefined)}
                />
            )}
            {adding !== undefined && (
                <AddDialog
                    kind={adding}
                    subject={subject}
                    onAdd={key => {
                        setAddKind(undefined);
                        setFreshItem({key, kind: adding});

                        select(key);
                    }}
                    onClose={() => setAddKind(undefined)}
                />
            )}
        </>
    );
}

interface GuideProps {
    readonly resolvable: boolean;
    readonly layers: readonly Layer[];
    readonly subject: string;
}

/** Fills the empty pane with a legend, because the layer mark is the one symbol a newcomer has to learn. */
function Guide({resolvable, layers, subject}: GuideProps): ReactElement {
    const {name: root} = useWorkspace();

    return (
        <div className="max-w-lg px-8 py-6 text-ink-soft">
            <p className="text-lead font-semibold text-ink">
                {resolvable ? `${subject} is built from ${layers.length} layers` : `What ${subject} sets`}
            </p>
            <p className="mt-1">
                {resolvable
                    ? "The top layer wins. The mark beside each item shows which layers set it."
                    : "An entry for one environment sits on top of the entry for all of them."}
            </p>
            <ol className="mt-5 grid gap-1.5">
                {layers.toReversed().map(layer => (
                    <li key={layer.key} className="flex items-center gap-3">
                        <span
                            aria-hidden="true"
                            className={`h-2 w-14 ${layer.here ? "bg-here" : "bg-ink"} ${layer.environment === undefined ? "mr-4" : "ml-4"}`}
                        />
                        <span className="text-ink">{layer.node.scope.kind === "root" ? root : layer.node.scope.name}</span>
                        <span>
                            {layer.environment === undefined ? "all environments" : `${layer.environment.name} only`}
                        </span>
                    </li>
                ))}
            </ol>
        </div>
    );
}
