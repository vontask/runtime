import {useQuery} from "@tanstack/react-query";
import {Link, useParams} from "@tanstack/react-router";
import {useMemo} from "react";
import type {ReactElement} from "react";

import {useWorkspace} from "@/app/workspace";
import {Empty, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";

import {sendActivationRequest} from "./activation-request";
import {
    buildPlacements,
    effectiveActivationsQuery,
    frameContext,
    managementPath,
    type Placement,
    type PlacementFilter,
    type PlacementLocation,
} from "./placement-queries";
import {extensionStateQuery} from "../extension-queries";
import {useSafeMode} from "../theme/theme-provider";
import {PluginFrame} from "../frame/plugin-frame";

const EMPTY: readonly Placement[] = [];

export interface LivePlacements {
    readonly loading: boolean;
    readonly placements: readonly Placement[];
}

/**
 * Running placements of one extension point type at a place. Nothing is fetched in safe mode, and while the
 * installation is known to have extensions switched off no frame is placed.
 */
export function useLivePlacements(filter: PlacementFilter, type: string): LivePlacements {
    const {id, principal} = useWorkspace();
    const safeMode: boolean = useSafeMode();
    const effective = useQuery({...effectiveActivationsQuery(id, filter), enabled: !safeMode});

    const placements: readonly Placement[] = useMemo(
        () => effective.data === undefined ? EMPTY : buildPlacements(effective.data, type),
        [effective.data, type],
    );

    const administers: boolean = principal.user?.administrator === true;

    const state = useQuery({
        ...extensionStateQuery,
        enabled: !safeMode && administers && placements.length > 0,
    });

    const waiting: boolean = administers && placements.length > 0 && state.data === undefined && state.isFetching;

    if (safeMode) {
        return {loading: false, placements: EMPTY};
    }

    if (waiting) {
        return {loading: true, placements: EMPTY};
    }

    if (state.data !== undefined && !state.data.effectiveEnabled) {
        return {loading: false, placements: EMPTY};
    }

    return {loading: effective.isPending, placements};
}

interface PluginPartProps {
    readonly placement: Placement;
    readonly location: PlacementLocation;
}

function PluginPart({placement, location}: PluginPartProps): ReactElement {
    const {id, slug} = useWorkspace();
    const context = useMemo(() => frameContext(id, placement, location), [id, placement, location]);
    const {activation, point, src} = placement;

    return (
        <div data-plugin-part={activation.packageId}>
            <p className="mb-3 text-note text-ink-mute">
                {activation.manifest.name} v{activation.version}
                {" · "}
                <span className="font-medium">Experimental plugin</span>
                {" · "}
                <Link
                    to="/$workspace/extensions/$activationId"
                    params={{workspace: slug, activationId: activation.id}}
                    className="text-here underline decoration-here/45 underline-offset-2 hover:decoration-here"
                >
                    Manage plugin
                </Link>
            </p>
            <PluginFrame
                src={src}
                title={point.title}
                context={context}
                request={sendActivationRequest}
                managementHref={managementPath(slug, activation.id)}
            />
        </div>
    );
}

interface WidgetsProps {
    readonly scopeId: string;
    readonly scopeName: string;
}

/** Dashboard widgets that active plugins place on the workspace overview. */
export function WorkspacePluginWidgets({scopeId, scopeName}: WidgetsProps): ReactElement {
    const {loading, placements} = useLivePlacements({scopeId}, "workspace.overview.widget");

    const location = useMemo<PlacementLocation>(
        () => ({scope: {kind: "workspace", id: scopeId, name: scopeName}}),
        [scopeId, scopeName],
    );

    if (loading || placements.length === 0) {
        return <></>;
    }

    return (
        <>
            {placements.map(placement => (
                <Section
                    key={`${placement.activation.id}:${placement.point.id}`}
                    title={placement.point.title}
                >
                    <PluginPart placement={placement} location={location} />
                </Section>
            ))}
        </>
    );
}

interface ScopePanelsProps {
    readonly scopeId: string;
    readonly scopeKind: "group" | "application";
    readonly scopeName: string;
}

/** Panels that active plugins place on a group or application page. */
export function ScopePluginPanels({scopeId, scopeKind, scopeName}: ScopePanelsProps): ReactElement {
    const type: string = scopeKind === "group" ? "group.page.panel" : "application.page.panel";
    const {loading, placements} = useLivePlacements({scopeId}, type);

    const location = useMemo<PlacementLocation>(
        () => ({scope: {kind: scopeKind, id: scopeId, name: scopeName}}),
        [scopeId, scopeKind, scopeName],
    );

    if (loading || placements.length === 0) {
        return <></>;
    }

    return (
        <div className="px-4 pt-6 sm:px-8">
            {placements.map(placement => (
                <Section key={`${placement.activation.id}:${placement.point.id}`} title={placement.point.title}>
                    <PluginPart placement={placement} location={location} />
                </Section>
            ))}
        </div>
    );
}

interface InstancePanelsProps {
    readonly scopeId: string;
    readonly scopeName: string;
    readonly instanceId: string;
    readonly instanceName: string;
}

/** Panels that active plugins place on an instance page. */
export function InstancePluginPanels(props: InstancePanelsProps): ReactElement {
    const {scopeId, scopeName, instanceId, instanceName} = props;
    const {loading, placements} = useLivePlacements({instanceId}, "instance.page.panel");

    const location = useMemo<PlacementLocation>(
        () => ({
            scope: {kind: "application", id: scopeId, name: scopeName},
            instance: {id: instanceId, name: instanceName},
        }),
        [scopeId, scopeName, instanceId, instanceName],
    );

    if (loading || placements.length === 0) {
        return <></>;
    }

    return (
        <div className="px-4 pt-6 pb-4 sm:px-8">
            {placements.map(placement => (
                <Section key={`${placement.activation.id}:${placement.point.id}`} title={placement.point.title}>
                    <PluginPart placement={placement} location={location} />
                </Section>
            ))}
        </div>
    );
}

export interface PluginPageEntry {
    readonly placement: Placement;
    readonly label: string;
}

/** Navigation entries for workspace pages that active plugins add. */
export function usePluginPageEntries(scopeId: string | undefined): readonly PluginPageEntry[] {
    const filter: PlacementFilter = useMemo(() => ({scopeId: scopeId ?? ""}), [scopeId]);
    const {placements} = useLivePlacements(filter, "workspace.page");

    return useMemo(() => placements.map(placement => ({
        placement,
        label: placement.point.navigation ?? placement.point.title,
    })), [placements]);
}

/** One workspace page of an active plugin, addressed by activation and extension point. */
export function PluginPageRoute(): ReactElement {
    const {slug, tree} = useWorkspace();
    const safeMode: boolean = useSafeMode();
    const scopeId: string = tree.root?.scope.id ?? "";
    const {activationId = "", pointId = ""} = useRouteIds();
    const filter: PlacementFilter = useMemo(() => ({scopeId}), [scopeId]);
    const {loading, placements} = useLivePlacements(filter, "workspace.page");

    const found: Placement | undefined = placements.find(placement =>
        placement.activation.id === activationId && placement.point.id === pointId);

    const location = useMemo<PlacementLocation>(() => {
        const scope = tree.root?.scope;

        return {scope: {kind: "workspace", id: scope?.id ?? "", name: scope?.name ?? ""}};
    }, [tree.root]);

    if (loading) {
        return <div className="px-4 pt-7 sm:px-8"><Pending /></div>;
    }

    if (found === undefined) {
        const reason: string = safeMode
            ? "Safe mode is on, so plugin pages are not loaded."
            : "The plugin may be inactive, degraded, or switched off for this installation.";

        return (
            <div className="px-4 pt-4 sm:px-8">
                <Empty
                    title="This plugin page is not available"
                    action={(
                        <Link
                            to="/$workspace/extensions"
                            params={{workspace: slug}}
                            className="text-note font-medium text-here underline decoration-here/45 underline-offset-2 hover:decoration-here"
                        >
                            Open plugins
                        </Link>
                    )}
                >
                    {reason}
                </Empty>
            </div>
        );
    }

    return (
        <Page
            title={found.point.title}
            trail={(
                <Link
                    to="/$workspace/extensions"
                    params={{workspace: slug}}
                    className="hover:text-ink hover:underline"
                >
                    Plugins
                </Link>
            )}
        >
            <PluginPart placement={found} location={location} />
        </Page>
    );
}

function useRouteIds(): {readonly activationId: string; readonly pointId: string} {
    const {activationId = "", pointId = ""} = useParams({strict: false});

    return {activationId, pointId};
}
