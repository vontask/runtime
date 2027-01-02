import {useMutation, useQuery, useQueryClient} from "@tanstack/react-query";
import {useMemo} from "react";
import type {ReactElement, ReactNode} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {listingQuery, manifestQuery, releaseQuery, textQuery} from "@/api/queries";
import {EnvironmentScope, useWorkspace, type Environment} from "@/app/workspace";
import {ConfigurationBrowser} from "@/features/configuration/configuration-browser";
import {ConfigurationLoader} from "@/features/configuration/configuration-state";
import type {DeployedFiles} from "@/features/configuration/item-state";
import {Button} from "@/ui/button";
import {Empty} from "@/ui/notice";

import {TEXT_LIMIT} from "./file-draft";
import {splitPath} from "./file-path";
import type {Entry} from "./live-tree";
import {explainSession} from "./session-text";

interface ViewProps {
    readonly instance: Schema<"Instance">;
    readonly node: ScopeNode;
    readonly environment: Environment;
    readonly lead: ReactNode;
    /** Returns to the live files with this one open. */
    readonly onLive: (path: string) => void;
}

/** The configuration that an instance gets, in the place of its live files and compared with what it runs. */
export function InstanceConfiguration({instance, node, environment, lead, onLive}: ViewProps): ReactElement {
    const {id, can} = useWorkspace();
    const {applicationId: scopeId, environmentId, desired, observed} = instance;
    const releaseId: string | undefined = observed.releaseId ?? desired.releaseId;
    const enabled: boolean = releaseId !== undefined && can("release.read", {scopeId, environmentId});
    const release = useQuery({...releaseQuery(id, releaseId ?? ""), enabled});
    const manifest = useQuery({...manifestQuery(id, releaseId ?? ""), enabled});

    const files: DeployedFiles | undefined = useMemo(
        () => manifest.data === undefined
            ? undefined
            : new Map(manifest.data.files.map(({path, digest}) => [path, digest])),
        [manifest.data],
    );

    function describe(published: number | undefined): string {
        const running: number | undefined = release.data?.revision;

        if (running === undefined) {
            return "";
        }

        return published === undefined || published === running
            ? ` This instance runs revision ${running}.`
            : ` Revision ${published} is published, and this instance runs revision ${running}.`;
    }

    return (
        <EnvironmentScope environment={environment}>
            <ConfigurationLoader node={node}>
                {state => (
                    <ConfigurationBrowser
                        {...state}
                        node={node}
                        style="file"
                        lead={lead}
                        files={files}
                        note={(
                            <>
                                Changes go to your draft. Once published, they reach every instance of{" "}
                                {node.scope.name} in {environment.name} at the next deployment.
                                {describe(state.effective?.revision)}
                            </>
                        )}
                        absence={(path, begin) => (
                            <LiveOnly
                                key={path}
                                instance={instance}
                                path={path}
                                onBegin={begin}
                                onLive={() => onLive(path)}
                            />
                        )}
                    />
                )}
            </ConfigurationLoader>
        </EnvironmentScope>
    );
}

interface AbsenceProps {
    readonly instance: Schema<"Instance">;
    readonly path: string;
    /** Begins the file in the configuration. Undefined for somebody who cannot change it. */
    readonly onBegin: ((text: string) => void) | undefined;
    readonly onLive: () => void;
}

/** Says that the open file has no counterpart in the configuration, and how it can get one. */
function LiveOnly({instance, path, onBegin, onLive}: AbsenceProps): ReactElement {
    const {id} = useWorkspace();
    const client = useQueryClient();
    const {folder, name} = splitPath(path);
    const listing = useQuery(listingQuery(id, instance.id, {path: folder, volume: undefined}));
    const entry: Entry | undefined = listing.data?.entries.find(item => item.name === name && item.kind === "file");

    // Variables were written into a rendered file, so its text could carry a secret into the configuration.
    const copyable: boolean = entry !== undefined && !entry.rendered && entry.size <= TEXT_LIMIT;

    const copy = useMutation({
        mutationFn: () => client.fetchQuery(textQuery(id, instance.id, {path, volume: undefined})),
        onSuccess: ({content}) => onBegin?.(content),
    });

    return (
        <Empty
            title="This file isn’t in the configuration"
            action={(
                <span className="flex flex-wrap gap-2">
                    {entry !== undefined && <Button onClick={onLive}>Open the live file</Button>}
                    {onBegin !== undefined && copyable && (
                        <Button busy={copy.isPending} onClick={() => copy.mutate()}>
                            Add it with its live content
                        </Button>
                    )}
                    {onBegin !== undefined && !copyable && !listing.isPending && (
                        <Button onClick={() => onBegin("")}>Add an empty file</Button>
                    )}
                </span>
            )}
        >
            {entry === undefined && `It isn’t on ${instance.name} either, as far as Runtime can see.`}
            {entry?.managed === true && `The release that ${instance.name} runs still has it. A deployment of the `
                + "present configuration removes it from there."}
            {entry?.managed === false && `It exists only on ${instance.name}, and deployments leave it alone. Once it `
                + "is part of the configuration, every instance gets it, and deployments replace edits to it."}
            {copy.error !== null && (
                <span role="alert" className="mt-2 block text-fail">{explainSession(copy.error).title}</span>
            )}
        </Empty>
    );
}
