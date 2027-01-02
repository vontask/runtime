import {useQuery} from "@tanstack/react-query";
import {useMemo} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import {ApiError, isCode, type Schema} from "@/api/client";
import {effectiveQuery, entriesQuery} from "@/api/queries";
import {useEnvironment, useWorkspace} from "@/app/workspace";
import {useDraft} from "@/features/drafts/working-draft";
import {ReachNote} from "@/features/groups/reach-note";
import {readViolations, type Violation} from "@/features/templates/template-definition";
import {Callout, Failure, Pending} from "@/ui/notice";

import {buildItems, type Item} from "./items";
import {listLayers, mergeHeld, type Layer} from "./layers";
import {ViolationList} from "./violation-list";

export interface ConfigurationState {
    readonly items: readonly Item[];
    readonly layers: readonly Layer[];
    readonly effective: Schema<"Effective"> | undefined;
}

interface StateProps {
    readonly node: ScopeNode;
    readonly children: (state: ConfigurationState) => ReactNode;
}

/** Loads the configuration that the viewed environment gets, and says what keeps it from being complete. */
export function ConfigurationLoader({node, children}: StateProps): ReactElement {
    const {id, environments, environment, name: root} = useWorkspace();
    const {scope} = node;
    const {draft, changes} = useDraft();
    const selectEnvironment = useEnvironment();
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
        // The address of a drafted result differs from that of the published one, and the tree stays meanwhile.
        placeholderData: previous => previous?.applicationId === scope.id && previous.environmentId === environment?.id
            ? previous
            : undefined,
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

    if (entries.isPending || (resolvable && effective.isPending)) {
        return <Pending rows={8} label="Loading configuration" />;
    }

    if (entries.error !== null) {
        return <Failure error={entries.error} subject="this configuration" retry={entries.refetch} />;
    }

    const subject: string = scope.kind === "root" ? root : scope.name;

    return (
        <>
            <div className="mb-3 grid gap-2 empty:hidden">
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
                        <p className="font-semibold">This configuration has errors and can’t be shown in full</p>
                        {violations.length === 0
                            ? <p>{effective.error.message}</p>
                            : <ViolationList violations={violations} />}
                        <p className="mt-1">Only what {subject} sets itself is shown until they are corrected.</p>
                    </Callout>
                )}
            </div>
            {children({items, layers, effective: resolved})}
        </>
    );
}
