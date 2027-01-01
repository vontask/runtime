/* eslint-disable @typescript-eslint/explicit-module-boundary-types -- Query options infer types from the schema. */
import {queryOptions} from "@tanstack/react-query";

import type {Schema} from "@/api/client";
import {api, ApiError, PAGE_SIZE, unwrap} from "@/api/client";
import type {ExtensionContext, ExtensionInstance, ExtensionScope} from "../../../../../sdk/dashboard/src/protocol";
import {workspaceExtensionsKey} from "../activations/activation-queries";

export type PlacementFilter =
    | {readonly scopeId: string}
    | {readonly instanceId: string};

export interface Placement {
    readonly activation: Schema<"ExtensionActivation">;
    readonly point: Schema<"ExtensionExtensionPoint">;
    readonly src: string;
}

export interface PlacementLocation {
    readonly scope: ExtensionScope;
    readonly instance?: ExtensionInstance;
}

export interface EffectiveActivations {
    readonly items: readonly Schema<"ExtensionActivation">[];
    readonly extensionsEnabled: boolean;
}

export function effectiveActivationsQuery(workspaceId: string, filter: PlacementFilter) {
    const filterKey: string = "scopeId" in filter ? `scope:${filter.scopeId}` : `instance:${filter.instanceId}`;

    return queryOptions({
        queryKey: [...workspaceExtensionsKey(workspaceId), "effective", filterKey],
        queryFn: async ({signal}): Promise<EffectiveActivations> => {
            const items: Schema<"ExtensionActivation">[] = [];

            let extensionsEnabled = true;
            let cursor: string | undefined;

            for (let count = 0; count < 50; count++) {
                const page = await unwrap(api.GET(
                    "/workspaces/{workspaceId}/extensions/activations",
                    {
                        signal,
                        params: {
                            path: {workspaceId},
                            query: "scopeId" in filter
                                ? {scopeId: filter.scopeId, limit: PAGE_SIZE, cursor}
                                : {instanceId: filter.instanceId, limit: PAGE_SIZE, cursor},
                        },
                    },
                ));

                items.push(...page.items);
                extensionsEnabled = extensionsEnabled && page.extensionsEnabled;

                if (page.nextCursor === undefined || page.nextCursor === "") {
                    return {items, extensionsEnabled};
                }

                cursor = page.nextCursor;
            }

            throw new ApiError("too_many_pages", "This list has more pages than a placement can read.", 200);
        },
        retry: false,
        staleTime: 10_000,
    });
}

/** The digest that package files are served under. */
export function activationDigest(activation: Schema<"ExtensionActivation">): string | undefined {
    const value: string = activation.digest;

    return /^[0-9a-f]{64}$/.test(value) ? value : undefined;
}

function entryUrl(digest: string, entry: string): string | undefined {
    if (entry === "" || entry.startsWith("/")) {
        return undefined;
    }

    const segments: readonly string[] = entry.split("/");

    if (segments.some(segment => segment === "" || segment === "." || segment === "..")) {
        return undefined;
    }

    return `/extensions/${digest}/${segments.map(encodeURIComponent).join("/")}`;
}

/** Running activations with a dashboard part of the requested type, each with the URL of its frame. */
export function buildPlacements(
    activations: readonly Schema<"ExtensionActivation">[],
    type: string,
): readonly Placement[] {
    const placements: Placement[] = [];

    for (const activation of activations) {
        if (activation.state !== "active") {
            continue;
        }

        const digest: string | undefined = activationDigest(activation);

        if (digest === undefined) {
            continue;
        }

        for (const point of activation.manifest.dashboard?.extensionPoints ?? []) {
            if (point.type !== type) {
                continue;
            }

            const src: string | undefined = entryUrl(digest, point.entry);

            if (src !== undefined) {
                placements.push({activation, point, src});
            }
        }
    }

    return placements;
}

export function frameContext(
    workspaceId: string,
    placement: Placement,
    location: PlacementLocation,
): ExtensionContext {
    const {activation} = placement;
    const permissions: readonly string[] = activation.approvedPermissions;

    return {
        workspaceId,
        scope: {...location.scope},
        ...(location.instance === undefined ? {} : {instance: {...location.instance}}),
        activationId: activation.id,
        packageId: activation.packageId,
        version: activation.version,
        permissions: [...permissions],
        locale: "en-AU",
    };
}

export function managementPath(slug: string, activationId: string): string {
    return `/${encodeURIComponent(slug)}/extensions/${encodeURIComponent(activationId)}`;
}
