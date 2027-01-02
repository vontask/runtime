import {useInfiniteQuery, useQuery} from "@tanstack/react-query";
import {useNavigate} from "@tanstack/react-router";
import {useState} from "react";
import type {ReactElement} from "react";

import type {ScopeNode} from "@/api/access";
import type {Schema} from "@/api/client";
import {releasesQuery, targetsQuery} from "@/api/queries";
import {useWorkspace} from "@/app/workspace";
import {DataTable, type Column} from "@/ui/data-table";
import {More} from "@/ui/ledger";
import {Item} from "@/ui/menu";
import {Moment} from "@/ui/moment";
import {Empty, Failure, Pending} from "@/ui/notice";
import {Status} from "@/ui/status";

import {DeployDialog} from "./deploy-dialog";
import {ReleaseName} from "./release-name";

/** Releases never change, so this list is also the list of places to roll back to. */
export function ReleasesView({node}: {readonly node: ScopeNode}): ReactElement {
    const {id, slug, environment, can, findEnvironment} = useWorkspace();
    const navigate = useNavigate();
    const {scope} = node;
    const releases = useInfiniteQuery(releasesQuery(id, {applicationId: scope.id, environmentId: environment?.id}));
    const targets = useQuery(targetsQuery(id, {applicationId: scope.id}));
    const [chosen, setChosenRelease] = useState<Schema<"Release">>();
    const active = new Set((targets.data ?? []).map(target => target.activeReleaseId));
    const items: readonly Schema<"Release">[] = releases.data?.pages.flatMap(page => page.items) ?? [];
    const destination = findEnvironment(chosen?.environmentId);

    if (releases.error !== null) {
        return <Failure error={releases.error} subject="releases" retry={releases.refetch} />;
    }

    if (releases.isPending) {
        return <Pending />;
    }

    if (items.length === 0) {
        return (
            <Empty title={environment === undefined ? "No releases yet" : `No releases for ${environment.name}`}>
                A release fixes one application&apos;s configuration for one environment. Deploying the latest
                configuration creates one.
            </Empty>
        );
    }

    const columns: readonly Column<Schema<"Release">>[] = [
        {
            key: "release",
            label: "Release",
            sort: ({revision}) => revision,
            render: release => (
                <>
                    <span className="font-semibold"><ReleaseName releaseId={release.id} /></span>
                    {active.has(release.id) && (
                        <span className="ml-3 text-note"><Status tone="settled">In use</Status></span>
                    )}
                </>
            ),
        },
        ...(environment === undefined ? [{
            key: "environment",
            label: "Environment",
            render: ({environmentId}: Schema<"Release">) => findEnvironment(environmentId)?.name,
        }] : []),
        {
            key: "files",
            label: "Files",
            numeric: true,
            sort: ({fileCount}) => fileCount,
            render: ({fileCount}) => fileCount,
        },
        {
            key: "created",
            label: "Created",
            sort: ({createdAt}) => createdAt,
            render: ({createdAt, author}) => (
                <><Moment at={createdAt} /> <span className="text-ink-mute">by {author.name}</span></>
            ),
        },
    ];

    return (
        <>
            <DataTable
                label="Releases"
                rows={items}
                columns={columns}
                identify={release => release.id}
                describe={({revision}) => `the release of revision ${revision}`}
                order="-created"
                menu={release => (
                    <>
                        <Item
                            onSelect={() => void navigate({
                                to: "/$workspace/releases/$releaseId",
                                params: {workspace: slug, releaseId: release.id},
                                search: previous => ({env: previous.env}),
                            })}
                        >
                            See its files and settings
                        </Item>
                        {!active.has(release.id)
                            && can("deployment.create", {scopeId: scope.id, environmentId: release.environmentId})
                            && <Item icon="start" onSelect={() => setChosenRelease(release)}>Deploy this release</Item>}
                    </>
                )}
            />
            <More query={releases} />
            {chosen !== undefined && destination !== undefined && (
                <DeployDialog
                    node={node}
                    environment={destination}
                    releaseId={chosen.id}
                    onClose={() => setChosenRelease(undefined)}
                />
            )}
        </>
    );
}
