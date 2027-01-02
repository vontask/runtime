import {useQuery} from "@tanstack/react-query";
import {useParams} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {manifestQuery, releaseQuery, secretsQuery, targetsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {ContentView, VariableValue} from "@/features/configuration/item-pane";
import {formatBytes} from "@/features/configuration/layers";
import {WorkloadSummary} from "@/features/configuration/workload-summary";
import {ScopeLink} from "@/features/fleet/scope-link";
import {countNoun} from "@/features/groups/group-text";
import {useAddress} from "@/features/loop/address";
import {Button} from "@/ui/button";
import {Digest} from "@/ui/copy";
import {Dialog} from "@/ui/dialog";
import {Cell, Ledger} from "@/ui/ledger";
import {Moment} from "@/ui/moment";
import {Failure, Pending} from "@/ui/notice";
import {Page, Section} from "@/ui/page";
import {SearchField, Toolbar} from "@/ui/toolbar";

import {DeployDialog} from "./deploy-dialog";

export function ReleasePage(): ReactElement {
    const {id, can, findScope, findEnvironment, holds} = useWorkspace();
    const {releaseId = ""} = useParams({strict: false});
    const release = useQuery(releaseQuery(id, releaseId));
    const manifest = useQuery(manifestQuery(id, releaseId));
    const secrets = useQuery({...secretsQuery(id), enabled: holds("secret.read")});
    const [opened, setOpenedPath] = useState<string>();
    const [{search = ""}, updateAddress] = useAddress();
    const [deploying, setDeployOpen] = useState(false);

    const targets = useQuery({
        ...targetsQuery(id, {
            applicationId: release.data?.applicationId,
            environmentId: release.data?.environmentId,
        }),
        enabled: release.data !== undefined,
    });

    if (release.error !== null) {
        return (
            <div className="px-4 pt-4 sm:px-6">
                <Failure error={release.error} subject="this release" retry={release.refetch} />
            </div>
        );
    }

    if (release.data === undefined) {
        return <div className="px-4 pt-4 sm:px-6"><Pending /></div>;
    }

    const {applicationId, environmentId, revision, digest, author, createdAt} = release.data;
    const node: ScopeNode | undefined = findScope(applicationId);
    const environment = findEnvironment(environmentId);
    const active: boolean = targets.data?.some(target => target.activeReleaseId === releaseId) ?? false;

    const files = (manifest.data?.files ?? []).filter(file => (
        file.path.toLowerCase().includes(search.trim().toLowerCase())
    ));

    function nameSecret({literal, secret}: Schema<"ManifestVariable">): Schema<"VariableSource"> {
        const name: string | undefined = secrets.data?.find(item => item.id === secret?.id)?.name;

        return {
            ...(literal === undefined ? {} : {literal}),
            ...(secret === undefined ? {} : {secret: {...secret, ...(name === undefined ? {} : {name})}}),
        };
    }

    return (
        <Page
            title={`Release of revision ${revision}`}
            crumbs={[<ScopeLink key="application" scopeId={applicationId} environmentId={environmentId} />]}
            summary={(
                <>
                    <span className="block">
                        The exact files and settings built for deploying{" "}
                        <ScopeLink scopeId={applicationId} environmentId={environmentId} /> to{" "}
                        {environment?.name ?? "an archived environment"}. A release never changes.
                    </span>
                    <span className="flex flex-wrap items-center gap-x-3">
                        {active && <span className="font-medium text-ink">In use now</span>}
                        <span>Built <Moment at={createdAt} /> by {author.name}</span>
                        <Digest value={digest} />
                    </span>
                </>
            )}
            actions={!active
                && node !== undefined
                && environment !== undefined
                && can("deployment.create", {scopeId: applicationId, environmentId})
                && (
                    <Button tone="primary" icon="deployment" onClick={() => setDeployOpen(true)}>
                        Deploy this release
                    </Button>
                )}
        >
            {manifest.error !== null && (
                <Failure error={manifest.error} subject="what this release contains" retry={manifest.refetch} />
            )}
            {manifest.isPending && <Pending rows={6} />}
            {manifest.data !== undefined && (
                <>
                    <Section title="Container and resources">
                        <WorkloadSummary workload={{...manifest.data.workload}} />
                    </Section>
                    <Section title="Files">
                        {manifest.data.files.length > 0 && (
                            <Toolbar label="File search">
                                <SearchField
                                    label="Search files"
                                    value={search}
                                    onChange={value => updateAddress({search: value})}
                                />
                                <span className="text-ink-mute">{countNoun(files.length, "file")}</span>
                            </Toolbar>
                        )}
                        {files.length === 0
                            ? (
                                <p className="py-2 text-ink-mute">
                                    {manifest.data.files.length === 0
                                        ? "This release has no files."
                                        : "No file matches."}
                                </p>
                            )
                            : (
                                <Ledger label="Files" columns={["Path", "Size", "Digest"]}>
                                    {files.map(file => (
                                        <tr key={file.path}>
                                            <Cell>
                                                <button
                                                    type="button"
                                                    onClick={() => setOpenedPath(file.path)}
                                                    className="text-left break-all decoration-edge underline-offset-3 hover:underline"
                                                >
                                                    {file.path}
                                                </button>
                                            </Cell>
                                            <Cell label="Size">{formatBytes(file.size)}</Cell>
                                            <Cell label="Digest"><Digest value={file.digest} /></Cell>
                                        </tr>
                                    ))}
                                </Ledger>
                            )}
                    </Section>
                    {manifest.data.variables.length > 0 && (
                        <Section title="Variables">
                            <Ledger label="Variables" columns={["Name", "Value"]}>
                                {manifest.data.variables.map(variable => (
                                    <tr key={variable.name}>
                                        <Cell><span className="font-mono text-code">{variable.name}</span></Cell>
                                        <Cell label="Value"><VariableValue source={nameSecret(variable)} /></Cell>
                                    </tr>
                                ))}
                            </Ledger>
                        </Section>
                    )}
                </>
            )}
            {opened !== undefined && (
                <Dialog open wide title={opened} onClose={() => setOpenedPath(undefined)}>
                    <div className="overflow-y-auto px-5 pb-5">
                        <ContentView path={opened} source={{kind: "release", releaseId, path: opened}} />
                    </div>
                </Dialog>
            )}
            {deploying && node !== undefined && environment !== undefined && (
                <DeployDialog
                    node={node}
                    environment={environment}
                    releaseId={releaseId}
                    onClose={() => setDeployOpen(false)}
                />
            )}
        </Page>
    );
}
