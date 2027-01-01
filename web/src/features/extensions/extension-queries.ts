/* eslint-disable @typescript-eslint/explicit-module-boundary-types -- Query options infer types from the schema. */
import {queryOptions, useQueryClient} from "@tanstack/react-query";

import {api, collect, PAGE_SIZE, unwrap} from "@/api/client";

export const extensionStateQuery = queryOptions({
    queryKey: ["extensions", "state"],
    queryFn: ({signal}) => unwrap(api.GET("/extensions/state", {signal})),
    retry: false,
});

export const extensionPackagesQuery = queryOptions({
    queryKey: ["extensions", "packages"],
    queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/extensions/packages", {
        signal,
        params: {query: {limit: PAGE_SIZE, cursor}},
    }))),
    retry: false,
});

export const extensionThemesQuery = queryOptions({
    queryKey: ["extensions", "themes"],
    queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/extensions/themes", {
        signal,
        params: {query: {limit: PAGE_SIZE, cursor}},
    }))),
    retry: false,
});

export const extensionKeysQuery = queryOptions({
    queryKey: ["extensions", "publisher-keys"],
    queryFn: ({signal}) => collect(cursor => unwrap(api.GET("/extensions/publisher-keys", {
        signal,
        params: {query: {limit: PAGE_SIZE, cursor}},
    }))),
    retry: false,
});

export function packageQuery(packageId: string) {
    return queryOptions({
        queryKey: ["extensions", "package", packageId],
        queryFn: ({signal}) => unwrap(api.GET("/extensions/packages/{packageId}", {
            signal,
            params: {path: {packageId: encodeURIComponent(packageId)}},
        })),
    });
}

/** Refreshes everything an installation extension change can affect: packages, themes, keys, state, and the theme. */
export function useExtensionRefresh(): () => Promise<void> {
    const client = useQueryClient();

    return async (): Promise<void> => {
        await Promise.all([
            client.invalidateQueries({queryKey: ["extensions"]}),
            client.invalidateQueries({queryKey: ["extension-active-theme"]}),
        ]);
    };
}
